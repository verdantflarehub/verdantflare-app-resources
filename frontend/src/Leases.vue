<script setup lang="ts">
// 资源管理 · 租约管理 — implements the approved v1.4 prototype (2026-12-13 increments).
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { AppSDK } from './sdk'
import { createScopedPolling } from './polling'
import { isGPUSchedulerResponse } from './model'
import type { GPUSchedulerResponse } from './model'
import {
  BLOCKING_LABELS, REASON_LABELS, STATUS_META, barGeometry, buildRows, conflictsOn, isHoldsResponse, rowEvents, rowTone,
  suggestBudget, timelineRange,
} from './leases'
import type { Hold, HoldsResponse, LeaseRow } from './leases'
import './leases.css'

const props = defineProps<{ sdk: AppSDK; active: boolean }>()

const holdsData = ref<HoldsResponse | null>(null), holdsError = ref(''), holdsState = ref<'loading' | 'ready' | 'error'>('loading')
const sched = ref<GPUSchedulerResponse | null>(null), schedError = ref('')
const now = ref(Date.now())
const rangeKey = ref<'today' | 'week'>('today')
const query = ref(''), typeFilter = ref('all'), statusFilter = ref('all'), cardFilter = ref('all')
const open = ref(new Set<string>()), details = ref(new Map<string, Hold>())
const highlight = ref(''), toast = ref('')

let holdsPolling: ReturnType<typeof createScopedPolling<HoldsResponse>> | undefined
let schedPolling: ReturnType<typeof createScopedPolling<GPUSchedulerResponse>> | undefined
let clock: ReturnType<typeof setInterval> | undefined

const canManage = computed(() => Boolean(holdsData.value?.viewer_can_manage))
const snapshot = computed(() => sched.value?.snapshot ?? null)
const cards = computed(() => [...(snapshot.value?.cards ?? [])].sort((a, b) => a.gpu_index - b.gpu_index))
const rows = computed(() => buildRows(holdsData.value?.result.holds ?? [], snapshot.value, now.value, undefined, holdsData.value?.user_names ?? {}))
const visibleRows = computed(() => {
  const q = query.value.trim().toLocaleLowerCase()
  return rows.value.filter(r => (typeFilter.value === 'all' || r.kind === typeFilter.value) &&
    (statusFilter.value === 'all' || r.status === statusFilter.value) &&
    (cardFilter.value === 'all' || String(r.cardIndex) === cardFilter.value) &&
    `${r.purpose} ${r.app} ${r.applicant}`.toLocaleLowerCase().includes(q))
})
const range = computed(() => timelineRange(rangeKey.value, now.value))
const heldCards = computed(() => cards.value.filter(c => rows.value.some(r => r.kind === 'slot' && ['active', 'ending'].includes(r.status) && r.gpuUUID === c.gpu_uuid)))
const kpis = computed(() => {
  const r = rows.value
  const scheduled = r.filter(x => x.status === 'scheduled').sort((a, b) => a.start - b.start)
  const waiting = r.filter(x => x.status === 'waiting')
  const total = cards.value.length || 2
  return {
    active: r.filter(x => x.kind === 'slot' && x.status === 'active').length,
    running: r.filter(x => x.kind === 'short' && x.status === 'running').length,
    scheduled: scheduled.length, nextStart: scheduled[0]?.start ?? null,
    waiting: waiting.length, waitingReason: waiting[0] ? waitingText(waiting[0], now.value) : '',
    free: total - heldCards.value.length, total,
  }
})
const ticks = computed(() => {
  const out: { left: number; text: string; minor: boolean }[] = []
  const R = range.value
  for (let t = R.start, i = 0; t < R.start + R.span; t += R.tick, i++) {
    const d = new Date(t)
    out.push({ left: (t - R.start) / R.span * 100, minor: i % 2 === 1,
      text: R.key === 'today' ? `${String(d.getHours()).padStart(2, '0')}:00` : `${d.getMonth() + 1}月${d.getDate()}日` })
  }
  return out
})
const nowPct = computed(() => {
  const R = range.value
  return now.value >= R.start && now.value <= R.start + R.span ? (now.value - R.start) / R.span * 100 : null
})

function fmt(n: number | null | undefined) { return n === null || n === undefined ? '—' : n.toLocaleString('en-US') }
function when(t: number | null) {
  if (t === null) return '长期'
  const d = new Date(t), today = new Date(now.value)
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
  return d.toDateString() === today.toDateString() ? `今天 ${hm}` : `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`
}
function dur(msv: number) {
  const m = Math.max(0, Math.round(msv / 60e3))
  return m >= 60 ? `${Math.floor(m / 60)} 小时 ${m % 60} 分` : `${m} 分`
}
function cardLabel(r: LeaseRow) { return r.cardIndex === null ? (r.kind === 'slot' ? '待选定' : '未分配') : `GPU ${r.cardIndex}` }
// Waiting covers two phases: the 10-minute barrier before start_at (the card is
// closed to new tasks while in-flight ones finish) and the overrun after start_at.
function waitingText(r: LeaseRow, t: number) {
  if (BLOCKING_LABELS[r.blocking]) return BLOCKING_LABELS[r.blocking]
  return r.start > t ? '开始前 10 分钟已锁卡，不再接收新任务' : '等待卡上在途任务结束'
}
function windowSub(r: LeaseRow) {
  const t = now.value
  if (r.kind === 'short') return r.lease?.blocking_reason && r.status === 'queued' ? `排队：${BLOCKING_LABELS[r.lease.blocking_reason] ?? r.lease.blocking_reason}` : `${when(r.start)} 起`
  if (r.status === 'active') return `已用 ${dur(t - (Date.parse(r.hold?.activated_at ?? '') || r.start))}` + (r.end !== null ? ` · 剩余 ${dur(r.end - t)} · 到点终止回收` : ' · 直到释放')
  if (r.status === 'scheduled') return `距开始 ${dur(r.start - t)} · 开始前 10 分钟锁卡` + (r.end !== null ? ` · 到 ${when(r.end)} 仍未生效即失败` : '')
  if (r.status === 'waiting') return r.start > t ? `距开始 ${dur(r.start - t)} · ${waitingText(r, t)}` : `等待 ${dur(t - r.start)} · ${waitingText(r, t)}`
  if (r.status === 'cancelled') return '已取消（未生效，无需回收）'
  if (r.status === 'closed' && r.end !== null) return `共 ${dur(r.end - r.start)}`
  return ''
}
function subLine(r: LeaseRow) {
  if (r.kind === 'short') return `${r.app} · 任务 ${r.lease?.holder_task_id ?? ''}`
  const bits = [r.app, `申请人 ${r.applicant || '—'}`]
  if (r.createdByAdmin) bits.push('管理员代建')
  if (r.hold?.config_key) bits.push(`配置 ${r.hold.config_key}`)
  return bits.join(' · ')
}
function measured(r: LeaseRow) {
  if (r.peak === null) return { line: `${fmt(r.budget)} MiB`, sub: r.kind === 'short' ? '实测：未提供' : '未经实测', cls: r.kind === 'short' ? '' : 'warn-text' }
  const ratio = r.peak / r.budget
  const cls = ratio > 1 ? 'danger-text' : ratio >= 0.9 ? 'warn-text' : ''
  return { line: `${fmt(r.budget)} / ${fmt(r.peak)} MiB`, sub: `实测峰值占预算 ${(ratio * 100).toFixed(1)}%${ratio > 1 ? ' · 超出预算（不强杀）' : ratio >= 0.9 ? ' · 接近预算' : ''}`, cls }
}
function actionsFor(r: LeaseRow): string[] {
  // Queued tasks never time out; people manage the queue by removing entries.
  if (r.kind === 'short') return r.status === 'running' ? ['adjust', 'extend', 'release'] : r.status === 'queued' ? ['cancel'] : []
  if (r.status === 'active') return ['adjust', 'extend', 'release']
  if (r.status === 'waiting') return ['force', 'adjust', 'cancel']
  if (r.status === 'scheduled') return ['adjust', 'extend', 'cancel']
  return []
}
const ACTION_META: Record<string, { label: (r: LeaseRow) => string; danger: boolean; icon: string }> = {
  adjust: { label: () => '调整预算', danger: false, icon: 'M4 6h9m4 0h3M4 12h3m4 0h9M4 18h11m4 0h1' },
  extend: { label: r => r.kind === 'short' ? '延长 / 缩短（截止时间）' : '延长 / 缩短', danger: false, icon: 'M12 9v4l3 2M9 2h6' },
  release: { label: r => r.kind === 'short' ? '释放（终止任务）' : '释放', danger: true, icon: 'M12 3v9M6.3 7a8 8 0 1 0 11.4 0' },
  cancel: { label: r => r.kind === 'short' ? '移出排队' : '取消预约', danger: true, icon: 'm6 6 12 12M6 18 18 6' },
  force: { label: () => '强制清场并生效', danger: true, icon: 'M13 2 4 14h7l-1 8 9-12h-7Z' },
}

async function toggleRow(r: LeaseRow) {
  if (open.value.has(r.id)) { open.value.delete(r.id); return }
  open.value.add(r.id)
  if (r.kind === 'slot') {
    const res = await post('detail', { hold_id: r.id })
    const h = (res?.result ?? null) as Hold | null
    if (h && h.hold_id === r.id) details.value.set(r.id, h)
  }
}
function locate(id: string) {
  const r = rows.value.find(x => x.id === id)
  if (!r) return
  if (!visibleRows.value.includes(r)) { query.value = ''; typeFilter.value = 'all'; statusFilter.value = 'all'; cardFilter.value = 'all' }
  highlight.value = id
  requestAnimationFrame(() => document.getElementById('lease-row-' + id)?.scrollIntoView({ behavior: 'smooth', block: 'center' }))
  setTimeout(() => { if (highlight.value === id) highlight.value = '' }, 1700)
}
function sparkPath(h: Hold | undefined, budget: number) {
  const s = h?.series ?? []
  if (s.length < 2) return null
  const peak = Math.max(...s.map(p => p.mib))
  const ymax = Math.max(budget, peak) * 1.12
  const W = 288, H = 96, n = s.length - 1
  const x = (i: number) => (i / n * W).toFixed(1), y = (v: number) => (H - v / ymax * H).toFixed(1)
  const line = s.map((p, i) => `${i ? 'L' : 'M'}${x(i)},${y(p.mib)}`).join(' ')
  return { line, area: `M0,${H} ${s.map((p, i) => `L${x(i)},${y(p.mib)}`).join(' ')} L${W},${H}Z`, budgetY: y(budget), warnY: y(budget * 0.9), peak }
}

// ---- requests ----
interface ActionResult { result?: unknown; code?: string }
async function post(action: string, body: Record<string, unknown>): Promise<ActionResult | null> {
  try {
    const res = await props.sdk.app.request({ path: `/api/v1/gpu-leases/${action}`, method: 'POST', body })
    const data = (res.data ?? null) as ActionResult | null
    if (res.status === 200) return data
    toast.value = errorText(data?.code, res.status)
    return null
  } catch {
    toast.value = '请求失败，请稍后重试。'
    return null
  }
}
function errorText(code: string | undefined, status: number) {
  if (status === 403 || code === 'PERMISSION_DENIED' || code === 'FORBIDDEN') return '需管理员权限。'
  if (code === 'VERSION_CONFLICT') return '该租约已被其他操作修改，已刷新，请重试。'
  if (code === 'CONFLICT') return '与同卡已有时段租约冲突，或当前状态不允许此操作。'
  if (status === 400) return '填写内容无效，请检查后重试。'
  return '操作失败，请稍后重试。'
}
async function refreshAll() { await Promise.all([holdsPolling?.refresh(), schedPolling?.refresh()]) }

// ---- dialog ----
type Mode = 'create' | 'adjust' | 'extend' | 'release' | 'cancel' | 'force'
const dialog = ref<HTMLDialogElement | null>(null)
const mode = ref<Mode>('create'), target = ref<LeaseRow | null>(null), busy = ref(false), dialogError = ref('')
const form = ref({ app: 'world-stage-ue5', purpose: '', configKey: '', startNow: true, start: '', longTerm: false, end: '', card: 'auto', budget: 0, deadline: '', clearDeadline: false, ack: false })
const suggestion = ref<{ budget: number; measured: boolean } | null>(null)

function toInput(t: number) {
  const d = new Date(t - new Date(t).getTimezoneOffset() * 60e3)
  return d.toISOString().slice(0, 16)
}
function fromInput(v: string) { const t = Date.parse(v); return Number.isFinite(t) ? t : null }
function openDialog(m: Mode, r: LeaseRow | null) {
  mode.value = m; target.value = r; dialogError.value = ''; busy.value = false
  const t = now.value
  form.value = {
    app: 'world-stage-ue5', purpose: '', configKey: '', startNow: true, start: toInput(t + 3600e3), longTerm: false, end: toInput(t + 2 * 3600e3),
    card: 'auto', budget: r?.budget ?? 29492, deadline: r?.end ? toInput(r.end) : toInput(t + 3600e3), clearDeadline: false, ack: false,
  }
  suggestion.value = null
  if (m === 'adjust' && r?.peak) suggestion.value = { budget: suggestBudget(r.peak), measured: true }
  dialog.value?.showModal()
}
function closeDialog() { if (!busy.value) dialog.value?.close() }
const createWindow = computed(() => {
  const start = form.value.startNow ? now.value : fromInput(form.value.start)
  const end = form.value.longTerm ? null : fromInput(form.value.end)
  return { start, end }
})
const createConflicts = computed(() => {
  const { start, end } = createWindow.value
  if (start === null) return []
  const cs = form.value.card === 'auto' ? cards.value : cards.value.filter(c => String(c.gpu_index) === form.value.card)
  const per = cs.map(c => conflictsOn(rows.value, c.gpu_uuid, start, end))
  return form.value.card === 'auto' ? (per.every(p => p.length) ? per.flat() : []) : per.flat()
})
const createCard = computed(() => form.value.card === 'auto' ? null : cards.value.find(c => String(c.gpu_index) === form.value.card) ?? null)
const createBlock = computed(() => {
  const { start, end } = createWindow.value
  if (!form.value.app.trim()) return '请填写使用方应用'
  if (start === null) return '请填写开始时间'
  if (end !== null && end <= start) return '结束时间必须晚于开始时间'
  if (!(form.value.budget > 0)) return '请填写预算'
  if (createConflicts.value.length) return `与同卡时段租约冲突：${createConflicts.value.map(r => r.purpose).join('、')}`
  return ''
})
async function lookupSuggestion() {
  if (!form.value.configKey.trim() || !form.value.app.trim()) return
  const res = await post('suggest', { holder_app_id: form.value.app.trim(), config_key: form.value.configKey.trim() })
  const s = res?.result as { budget_mib?: number; measured?: boolean } | undefined
  if (s?.measured && s.budget_mib) { suggestion.value = { budget: s.budget_mib, measured: true }; form.value.budget = s.budget_mib }
}

async function submit() {
  if (busy.value) return
  const r = target.value
  let action = '', body: Record<string, unknown> = {}
  switch (mode.value) {
    case 'create': {
      if (createBlock.value) return
      const { start, end } = createWindow.value
      action = 'create'
      body = { holder_app_id: form.value.app.trim(), idempotency_key: crypto.randomUUID(), purpose: form.value.purpose.trim(), config_key: form.value.configKey.trim(),
        budget_mib: Math.round(form.value.budget), ...(form.value.startNow ? {} : { start_at: new Date(start!).toISOString() }),
        ...(end === null ? {} : { deadline_at: new Date(end).toISOString() }), ...(createCard.value ? { preferred_gpu_uuid: createCard.value.gpu_uuid } : {}) }
      break
    }
    case 'adjust':
      if (!r || !(form.value.budget > 0)) return
      action = r.kind === 'short' ? 'lease-patch' : 'patch'
      body = r.kind === 'short' ? { lease_id: r.id, budget_mib: Math.round(form.value.budget) } : { hold_id: r.id, version: r.version, budget_mib: Math.round(form.value.budget) }
      break
    case 'extend': {
      if (!r) return
      const d = form.value.clearDeadline ? null : fromInput(form.value.deadline)
      if (!form.value.clearDeadline && (d === null || d <= now.value)) { dialogError.value = '截止时间必须晚于现在'; return }
      action = r.kind === 'short' ? 'lease-patch' : 'patch'
      body = r.kind === 'short'
        ? { lease_id: r.id, ...(d === null ? { clear_admin_deadline: true } : { admin_deadline_at: new Date(d).toISOString() }) }
        : { hold_id: r.id, version: r.version, ...(d === null ? { clear_deadline: true } : { deadline_at: new Date(d).toISOString() }) }
      break
    }
    case 'release': case 'cancel':
      if (!r || !form.value.ack) return
      action = r.kind === 'short' ? 'lease-terminate' : 'release'
      body = r.kind === 'short' ? { lease_id: r.id, reason: mode.value === 'cancel' ? 'admin_queue_cancel' : 'admin_release' } : { hold_id: r.id }
      break
    case 'force':
      if (!r || !form.value.ack) return
      action = 'force-clear'
      body = { hold_id: r.id }
      break
  }
  busy.value = true; dialogError.value = ''
  const res = await post(action, body)
  busy.value = false
  if (!res) { dialogError.value = toast.value; toast.value = ''; await refreshAll(); return }
  if (mode.value === 'force') {
    const fc = res.result as { terminated_leases?: string[]; blocking_residencies?: string[] } | undefined
    const left = fc?.blocking_residencies ?? []
    toast.value = `已强制清场 ${fc?.terminated_leases?.length ?? 0} 个任务` + (left.length ? `；常驻实例 ${left.join('、')} 仍占用显存，请在任务监控中对其执行强制清场。` : '，回收核验后时段生效。')
  } else toast.value = '已提交，记录已写入调度事件。'
  dialog.value?.close()
  await refreshAll()
}

watch(() => props.active, a => { holdsPolling?.setEnabled(a); schedPolling?.setEnabled(a) })
onMounted(() => {
  holdsPolling = createScopedPolling(props.sdk, '/api/v1/gpu-leases', isHoldsResponse, res => {
    holdsState.value = res.state; holdsData.value = res.data; holdsError.value = res.message
  }, undefined, props.active)
  schedPolling = createScopedPolling(props.sdk, '/api/v1/gpu-scheduler', isGPUSchedulerResponse, res => {
    sched.value = res.data; schedError.value = res.message
  }, undefined, props.active)
  clock = setInterval(() => { now.value = Date.now() }, 30e3)
  void refreshAll()
})
onBeforeUnmount(() => {
  holdsPolling?.dispose?.(); schedPolling?.dispose?.()
  if (clock) clearInterval(clock)
  dialog.value?.close()
})
defineExpose({ refresh: refreshAll })
</script>

<template>
  <div class="lease-view">
    <p v-if="toast" class="notice" role="status">{{ toast }}</p>
    <p v-if="holdsError || schedError" class="notice warning" role="alert">{{ holdsError || schedError }}</p>
    <div class="lease-toolbar-actions" style="justify-content:flex-end;margin-bottom:12px">
      <button v-if="canManage" type="button" class="button primary" @click="openDialog('create', null)">+ 新建</button>
      <span v-else class="act-wrap" tabindex="0" title="需管理员"><button type="button" class="button primary" disabled>+ 新建</button></span>
    </div>

    <div class="kpi-grid">
      <div class="kpi"><div class="kpi-label">生效中</div><div class="kpi-value">{{ kpis.active }}<small>个时段租约</small></div><div class="kpi-foot">短租约 {{ kpis.running }} 个运行中</div></div>
      <div class="kpi"><div class="kpi-label">已预约</div><div class="kpi-value">{{ kpis.scheduled }}<small>个</small></div><div class="kpi-foot">{{ kpis.nextStart ? '最近 ' + when(kpis.nextStart) : '暂无预约' }}</div></div>
      <div class="kpi"><div class="kpi-label">等待生效</div><div class="kpi-value">{{ kpis.waiting }}<small>个</small></div><div class="kpi-foot">{{ kpis.waiting ? kpis.waitingReason : '无阻塞' }}</div></div>
      <div class="kpi"><div class="kpi-label">可用物理卡</div><div class="kpi-value">{{ kpis.free }}<small>/ {{ kpis.total }} 张</small></div><div class="kpi-foot">{{ heldCards.length === 0 ? '两张卡均可调度' : heldCards.length === kpis.total ? '两张卡均被时段租约占用' : heldCards.map(c => 'GPU ' + c.gpu_index).join('、') + ' 被时段租约占用' }}</div></div>
    </div>
    <div style="height:16px"></div>

    <section class="lease-timeline-panel" aria-label="GPU 时间轴">
      <div class="tl-head">
        <div><h3>GPU 时间轴</h3><p style="font-size:11px;color:var(--muted);margin-top:3px">与列表共用同一份租约数据 · 悬停查看用途、起止与预算，点击定位到列表行</p></div>
        <div class="tl-head-right">
          <div class="chips" role="group" aria-label="时间范围">
            <button v-for="k in (['today', 'week'] as const)" :key="k" type="button" class="chip" :aria-pressed="rangeKey === k" @click="rangeKey = k">{{ timelineRange(k, now).label }}</button>
          </div>
          <span>本地时区</span>
        </div>
      </div>
      <div class="tl-grid">
        <div></div>
        <div class="tl-axis">
          <span v-for="(t, i) in ticks" :key="i" class="tl-tick" :class="{ 'edge-start': i === 0, minor: t.minor }" :style="{ left: t.left + '%' }">{{ t.text }}</span>
          <span v-if="nowPct !== null" class="tl-now-label" :style="{ left: nowPct + '%' }">现在</span>
        </div>
        <template v-for="c in cards" :key="c.gpu_uuid">
          <div class="tl-label" :title="c.gpu_uuid"><b>GPU {{ c.gpu_index }}</b><small class="tl-model">{{ c.model_name }} · {{ fmt(c.total_vram_mib) }} MiB</small></div>
          <div class="tl-track">
            <template v-for="(r, i) in rows.filter(x => x.gpuUUID === c.gpu_uuid)" :key="r.id">
              <button v-if="barGeometry(r, range, now)" type="button" class="tl-bar"
                :class="[r.kind === 'short' ? 'short lane-' + (i % 2) : r.status, rowTone(r) ? 'tone-' + rowTone(r) : '', { 'open-end': barGeometry(r, range, now)!.openEnd }]"
                :style="{ left: barGeometry(r, range, now)!.left + '%', width: barGeometry(r, range, now)!.width + '%' }"
                :title="`${r.purpose} · ${r.kind === 'slot' ? '时段租约' : '短租约'} · ${STATUS_META[r.status][0]}\n${when(r.start)} → ${r.end === null ? (r.kind === 'short' ? '任务进行中' : '长期') : when(r.end)}\n预算 ${fmt(r.budget)} MiB · 实测峰值 ${r.peak === null ? '未经实测' : fmt(r.peak) + ' MiB'}`"
                :aria-label="`${r.purpose}，${when(r.start)} 起，定位到列表行`" @click="locate(r.id)">
                <span v-if="r.kind === 'slot'" class="tl-text">{{ r.status === 'scheduled' ? '已预约 · ' : r.status === 'waiting' ? '等待生效 · ' : r.status === 'ending' ? '结束中 · ' : ['closed', 'cancelled', 'failed'].includes(r.status) ? '已结束 · ' : '' }}{{ r.purpose }}</span>
                <span v-if="barGeometry(r, range, now)!.openEnd" class="tl-open-arrow">长期 →</span>
              </button>
            </template>
            <i v-if="nowPct !== null" class="tl-now" :style="{ left: nowPct + '%' }"></i>
          </div>
        </template>
      </div>
      <div class="tl-legend">
        <span><i class="tl-swatch solid"></i>时段租约生效</span>
        <span><i class="tl-swatch hatch"></i>已预约 / 等待生效</span>
        <span><i class="tl-swatch light"></i>短租约（任务）</span>
        <span><i class="tl-swatch closed"></i>已结束</span>
        <span><i class="tl-swatch now"></i>当前时间</span>
        <span>黄框 ≥ 预算 90% · 红框 &gt; 预算</span>
      </div>
    </section>

    <div class="section-head"><h2>租约列表</h2><span>{{ rows.length }} 个 · 时段租约 {{ rows.filter(r => r.kind === 'slot').length }} · 短租约 {{ rows.filter(r => r.kind === 'short').length }}</span></div>
    <div class="filter-toolbar">
      <label class="search"><input v-model="query" aria-label="搜索租约" placeholder="搜索用途、应用或申请人…"></label>
      <label class="filter-status">类型 <select v-model="typeFilter" class="filter-select" aria-label="租约类型"><option value="all">全部</option><option value="slot">时段租约</option><option value="short">短租约</option></select></label>
      <label class="filter-status">状态 <select v-model="statusFilter" class="filter-select" aria-label="租约状态"><option value="all">全部</option><option v-for="(m, k) in STATUS_META" :key="k" :value="k">{{ m[0] }}</option></select></label>
      <label class="filter-status">物理卡 <select v-model="cardFilter" class="filter-select" aria-label="物理卡"><option value="all">全部</option><option v-for="c in cards" :key="c.gpu_uuid" :value="String(c.gpu_index)">GPU {{ c.gpu_index }}</option></select></label>
    </div>
    <div v-if="holdsState === 'loading' && !holdsData" class="empty-state panel">正在读取租约…</div>
    <div v-else-if="!rows.length" class="empty-state panel">当前没有 GPU 租约<button v-if="canManage" type="button" class="button" style="margin-left:12px" @click="openDialog('create', null)">新建</button></div>
    <div v-else class="table-panel panel lease-table">
      <table aria-label="GPU 租约列表">
        <thead><tr><th>用途 / 应用</th><th>类型</th><th>物理卡</th><th>状态</th><th>预算 / 实测峰值</th><th>起止时间</th><th>操作</th></tr></thead>
        <tbody>
          <template v-for="r in visibleRows" :key="r.id">
            <tr :id="'lease-row-' + r.id" :class="[rowTone(r) ? 'tone-' + rowTone(r) : '', { flash: highlight === r.id }]">
              <td data-label="用途 / 应用"><button type="button" class="link-button cell-main" :aria-expanded="open.has(r.id)" @click="toggleRow(r)">{{ r.purpose }}</button><span class="cell-sub">{{ subLine(r) }}</span></td>
              <td data-label="类型">{{ r.kind === 'slot' ? '时段租约' : '短租约' }}<span class="cell-sub">{{ r.kind === 'slot' ? '整卡独占' : '续租维持' }}</span></td>
              <td data-label="物理卡">{{ cardLabel(r) }}</td>
              <td data-label="状态"><span class="badge" :class="STATUS_META[r.status][1]">{{ STATUS_META[r.status][0] }}</span><span v-if="r.status === 'waiting' || r.status === 'ending'" class="cell-sub">{{ r.status === 'ending' ? '回收中：封口 → container_exited → 0-MiB 核验' : (BLOCKING_LABELS[r.blocking] ?? '') }}</span></td>
              <td data-label="预算 / 实测峰值" class="number"><span class="budget-line">{{ measured(r).line }}</span><span class="cell-sub" :class="measured(r).cls">{{ measured(r).sub }}</span></td>
              <td data-label="起止时间">{{ r.kind === 'short' ? '任务进行中' : `${when(r.start)} → ${when(r.end)}` }}<span class="cell-sub">{{ windowSub(r) }}</span></td>
              <td data-label="操作">
                <div class="lease-actions">
                  <div v-if="actionsFor(r).length" class="lease-ico-row">
                    <template v-for="a in actionsFor(r)" :key="a">
                      <button v-if="canManage" type="button" class="button icon-only lease-ico" :class="{ danger: ACTION_META[a].danger }" :title="ACTION_META[a].label(r)" :aria-label="ACTION_META[a].label(r)" @click="openDialog(a as Mode, r)">
                        <svg class="icon" viewBox="0 0 24 24" aria-hidden="true"><path :d="ACTION_META[a].icon" /><circle v-if="a === 'extend'" cx="12" cy="13" r="8" /></svg>
                      </button>
                      <span v-else class="act-wrap" tabindex="0" title="需管理员" aria-label="需管理员"><button type="button" class="button icon-only lease-ico" disabled><svg class="icon" viewBox="0 0 24 24" aria-hidden="true"><path :d="ACTION_META[a].icon" /></svg></button></span>
                    </template>
                  </div>
                  <span v-else-if="r.status === 'ending'" class="disabled-action" title="回收完成前不可再次操作">回收中 ⓘ</span>
                  <span v-else class="disabled-action">—</span>
                </div>
              </td>
            </tr>
            <tr v-if="open.has(r.id)" class="row-detail"><td colspan="7"><div class="inline-detail">
              <div class="lease-meta-grid">
                <div>{{ r.kind === 'slot' ? '时段 ID' : '租约 ID' }}<b>{{ r.id }}</b></div>
                <div>物理卡<b>{{ r.gpuUUID || '—' }}</b></div>
                <div>版本<b>version {{ r.version }}</b></div>
                <div v-if="r.lease">栅栏令牌<b>{{ r.lease.fencing_token }}</b></div>
                <div v-if="r.lease">Pod<b>{{ r.lease.pod_uid || '未绑定' }}</b></div>
                <div v-if="r.hold">预算依据<b>{{ r.hold.budget_measured ? '实测峰值 × 1.2' : '声明上限 × 1.2（未经实测）' }}</b></div>
              </div>
              <div class="lease-detail-cols">
                <div><h4>近 24 小时实测显存</h4>
                  <template v-if="sparkPath(details.get(r.id), r.budget)">
                    <svg class="spark" viewBox="0 0 288 96" preserveAspectRatio="none" role="img" :aria-label="`${r.purpose} 实测显存曲线`">
                      <line class="sp-budget" x1="0" x2="288" :y1="sparkPath(details.get(r.id), r.budget)!.budgetY" :y2="sparkPath(details.get(r.id), r.budget)!.budgetY" />
                      <line class="sp-warn" x1="0" x2="288" :y1="sparkPath(details.get(r.id), r.budget)!.warnY" :y2="sparkPath(details.get(r.id), r.budget)!.warnY" />
                      <path class="sp-area" :d="sparkPath(details.get(r.id), r.budget)!.area" /><path class="sp-line" :d="sparkPath(details.get(r.id), r.budget)!.line" />
                    </svg>
                    <div class="spark-legend"><span><i></i>实测显存（峰值 {{ fmt(sparkPath(details.get(r.id), r.budget)!.peak) }} MiB）</span><span><i class="b"></i>预算 {{ fmt(r.budget) }}</span><span><i class="w"></i>90% 告警 {{ fmt(Math.round(r.budget * 0.9)) }}</span></div>
                  </template>
                  <div v-else class="spark-empty">{{ r.kind === 'short' ? '短租约曲线未提供' : '未经实测 · 生效后按容器显存采样' }}</div>
                </div>
                <div><h4>事件记录（调度事件）</h4>
                  <ol v-if="rowEvents(snapshot?.recent_events ?? [], r.id).length" class="event-log">
                    <li v-for="e in rowEvents(snapshot?.recent_events ?? [], r.id)" :key="e.event_id"><time>{{ when(Date.parse(e.occurred_at)) }}</time><span><b>{{ REASON_LABELS[e.reason_code] ?? e.reason_code }}</b> · {{ e.from_state || '—' }} → {{ e.to_state }}<br>GPU {{ e.gpu_index }} · 事件 #{{ e.card_event_seq }}</span></li>
                  </ol>
                  <p v-else style="font-size:11px;color:var(--muted)">近期调度事件窗口内无记录。</p>
                </div>
              </div>
            </div></td></tr>
          </template>
        </tbody>
      </table>
      <div class="table-caption">显示 {{ visibleRows.length }} / {{ rows.length }} 个租约</div>
    </div>
    <p class="table-note">预算与实测分列：实测峰值来自按容器归属的显存采样，无实测值显示“未经实测”而不填零。运行中任务（短租约）可调整预算、设置截止时间或释放终止；时段租约等待生效时可强制清场。时段租约独占整卡，预算只作展示与告警，不参与准入。终止与清场均需二次确认，写操作与调度变化统一记入调度事件。</p>

    <dialog ref="dialog" class="wide" aria-labelledby="lease-dialog-title" @cancel.prevent="closeDialog">
      <form @submit.prevent="submit">
        <div class="dialog-head"><h2 id="lease-dialog-title">{{ { create: '新建', adjust: '调整预算', extend: target?.kind === 'short' ? '设置截止时间' : '延长 / 缩短', release: target?.kind === 'short' ? '释放（终止任务）' : '释放时段租约', cancel: target?.kind === 'short' ? '移出排队' : '取消预约', force: '强制清场并生效' }[mode] }}</h2><button type="button" class="button" :disabled="busy" @click="closeDialog">取消</button></div>
        <div v-if="target" class="dialog-kv"><p>用途：<b>{{ target.purpose }}</b></p><p>应用：<b>{{ target.app }}</b> · {{ cardLabel(target) }} · {{ STATUS_META[target.status][0] }}</p></div>

        <template v-if="mode === 'create'">
          <div class="lease-form-grid">
            <label class="field">使用方应用<input v-model="form.app" type="text" autocomplete="off" placeholder="world-stage-ue5"></label>
            <label class="field">用途说明<input v-model="form.purpose" type="text" maxlength="200" placeholder="如 60 分钟演唱"></label>
            <label class="field full">配置键（可选，World 填项目修订与增强档，用于沿用与实测预算）<input v-model="form.configKey" type="text" maxlength="256" @change="lookupSuggestion"></label>
            <div class="field"><span>开始</span><div class="radio-row"><label><input v-model="form.startNow" type="radio" :value="true">立即</label><label><input v-model="form.startNow" type="radio" :value="false">指定时间</label></div><input v-if="!form.startNow" v-model="form.start" type="datetime-local"></div>
            <div class="field"><span>结束</span><div class="radio-row"><label><input v-model="form.longTerm" type="radio" :value="false">指定时间</label><label><input v-model="form.longTerm" type="radio" :value="true">长期（直到释放）</label></div><input v-if="!form.longTerm" v-model="form.end" type="datetime-local"></div>
            <label class="field">偏好物理卡<select v-model="form.card" class="filter-select"><option value="auto">自动选择</option><option v-for="c in cards" :key="c.gpu_uuid" :value="String(c.gpu_index)">GPU {{ c.gpu_index }}</option></select></label>
            <label class="field">预算 MiB<input v-model.number="form.budget" type="number" min="1024" max="32607"></label>
          </div>
          <div class="conflict-box" :class="createBlock ? 'bad' : 'ok'"><p>{{ createBlock || '无冲突。开始时卡上若有在途任务将等待其结束；生效前管理员可强制清场。' }}</p><p v-if="suggestion">建议值 = 实测峰值 × 1.2 = {{ fmt(suggestion.budget) }} MiB（已填入）</p></div>
        </template>

        <template v-else-if="mode === 'adjust'">
          <p v-if="target?.kind === 'slot'" style="font-size:12px">时段租约独占整卡，预算只作展示与 90% 告警，不影响准入。</p>
          <div class="conflict-box" :class="suggestion ? 'ok' : 'warn'"><p>{{ suggestion ? `建议值 = 实测峰值 × 1.2 = ${fmt(suggestion.budget)} MiB（向上取整）` : '尚未经实测，可按声明上限 × 1.2 手填，完成一次完整运行后再按实测收紧。' }}</p></div>
          <label class="field">新预算 MiB<input v-model.number="form.budget" type="number" min="1024" max="32607"></label>
          <p style="font-size:12px">保存后即时生效，使用方无需重启；调整记入调度事件（操作人、前后值）。</p>
          <div v-if="suggestion" class="dialog-actions" style="justify-content:flex-start"><button type="button" class="button" @click="form.budget = suggestion!.budget">采用建议值</button></div>
        </template>

        <template v-else-if="mode === 'extend'">
          <label class="field">{{ target?.kind === 'short' ? '截止时间（到点终止任务）' : '新的结束时间' }}<input v-model="form.deadline" type="datetime-local" :disabled="form.clearDeadline"></label>
          <label class="check-row neutral"><input v-model="form.clearDeadline" type="checkbox"><span>{{ target?.kind === 'short' ? '不设截止，随任务自然结束' : '改为长期（直到释放）' }}</span></label>
        </template>

        <template v-else>
          <p v-if="mode === 'force'">将封口并终止卡上其他应用的在途任务（保留已落盘文件），回收核验后时段立即生效。被终止任务记为“被独占租约强制清场”。卡上若有常驻实例仍占用显存，需在任务监控中对其执行强制清场。</p>
          <p v-else-if="mode === 'cancel' && target?.kind === 'short'">该任务仍在排队、尚未占卡。移出后所属应用下次查询即看到已结束，记为“被管理员移出排队”；排队不设超时，由人工管理。</p>
          <p v-else-if="mode === 'cancel'">取消后该时段不再生效，无需回收。</p>
          <p v-else-if="target?.kind === 'short'">将封口该任务租约并终止其 Pod，由调度对账核验 container_exited 与 0-MiB 后回收，记为“被管理员释放”。</p>
          <p v-else>时段进入结束中：封口并终止持有应用在该卡上的任务，回收完成后转为已结束。</p>
          <label class="check-row"><input v-model="form.ack" type="checkbox" :disabled="busy"><span>我已知晓此操作会{{ mode === 'cancel' ? (target?.kind === 'short' ? '移出该排队任务' : '取消该预约') : '中断相关任务' }}，并以管理员身份写入调度事件。</span></label>
        </template>

        <p v-if="dialogError" class="release-warning" role="alert">{{ dialogError }}</p>
        <div class="dialog-actions">
          <button type="button" class="button" :disabled="busy" @click="closeDialog">取消</button>
          <button type="submit" class="button" :class="['release', 'cancel', 'force'].includes(mode) ? 'danger' : 'primary'"
            :disabled="busy || (mode === 'create' && Boolean(createBlock)) || (['release', 'cancel', 'force'].includes(mode) && !form.ack)">{{ busy ? '提交中…' : { create: '新建', adjust: '保存预算', extend: '保存', release: '确认释放', cancel: target?.kind === 'short' ? '确认移出' : '确认取消', force: '确认强制清场' }[mode] }}</button>
        </div>
      </form>
    </dialog>
  </div>
</template>
