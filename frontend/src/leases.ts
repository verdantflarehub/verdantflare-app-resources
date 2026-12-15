// GPU lease management (租约管理) view model. Exclusive card holds come from
// /api/v1/gpu-leases; running task leases ("短租约") and the event log come from the
// scheduler snapshot (/api/v1/gpu-scheduler), the single event source.
import type { GPUSchedulerEvent, GPUSchedulerLease, GPUSchedulerSnapshot } from './model.ts'

export interface Hold {
  hold_id: string
  node_uid: string
  gpu_uuid: string
  preferred_gpu_uuid?: string
  holder_app_id: string
  purpose: string
  requested_by: string
  created_by_admin: boolean
  config_key: string
  start_at: string
  deadline_at: string | null
  budget_mib: number
  budget_measured: boolean
  observed_peak_mib: number | null
  state: 'scheduled' | 'waiting' | 'active' | 'ending' | 'closed' | 'failed' | 'cancelled'
  blocking_reason: string
  end_reason?: string
  activated_at: string | null
  ended_at: string | null
  version: number
  created_at: string
  updated_at: string
  series?: { at: string; mib: number }[]
}

export interface HoldsResponse {
  result: { holds: Hold[] }
  viewer_can_manage: boolean
  request_id?: string
  /** requested_by user ID → username, resolved by Core within the viewer's organisation. */
  user_names?: Record<string, string>
}

export function isHoldsResponse(value: unknown): value is HoldsResponse {
  if (!value || typeof value !== 'object') return false
  const v = value as Partial<HoldsResponse>
  if (typeof v.viewer_can_manage !== 'boolean' || !v.result || !Array.isArray(v.result.holds)) return false
  return v.result.holds.every(h => h && typeof h === 'object' &&
    typeof h.hold_id === 'string' && typeof h.gpu_uuid === 'string' && typeof h.holder_app_id === 'string' &&
    typeof h.state === 'string' && typeof h.start_at === 'string' && typeof h.budget_mib === 'number' && typeof h.version === 'number')
}

export type RowStatus = 'scheduled' | 'waiting' | 'active' | 'running' | 'queued' | 'ending' | 'closed' | 'failed' | 'cancelled'

export interface LeaseRow {
  id: string
  kind: 'slot' | 'short'
  purpose: string
  app: string
  applicant: string
  createdByAdmin: boolean
  cardIndex: number | null
  gpuUUID: string
  status: RowStatus
  start: number // epoch ms
  end: number | null // epoch ms; null = open ended
  budget: number
  peak: number | null
  measured: boolean
  blocking: string
  version: number
  hold?: Hold
  lease?: GPUSchedulerLease
}

export function missingPeakLabel(row: LeaseRow) {
  if (row.kind === 'short') return { sub: '实测：未提供', cls: '' }
  return row.measured
    ? { sub: '暂无实测峰值', cls: '' }
    : { sub: '预算未经实测', cls: 'warn-text' }
}

export const STATUS_META: Record<RowStatus, [string, string]> = {
  scheduled: ['已预约', ''],
  waiting: ['等待生效', 'warning'],
  active: ['生效中', 'good'],
  running: ['运行中', 'good'],
  queued: ['排队中', 'warning'],
  ending: ['结束中', 'warning'],
  closed: ['已结束', ''],
  failed: ['失败', 'danger'],
  cancelled: ['已取消', ''],
}

const ms = (iso: string | null | undefined) => {
  const t = iso ? Date.parse(iso) : NaN
  return Number.isFinite(t) ? t : null
}

function shortStatus(state: string): RowStatus | null {
  if (state === 'leased' || state === 'running' || state === 'legacy_acquired') return 'running'
  if (state === 'queued' || state === 'draining' || state === 'preparing') return 'queued'
  if (state === 'releasing' || state === 'reclaiming' || state === 'reconciling') return 'ending'
  return null
}

// firstSeen returns the earliest event time for an entity in the snapshot window.
function firstSeen(events: GPUSchedulerEvent[], id: string): number | null {
  let best: number | null = null
  for (const e of events) {
    if (e.entity_id !== id) continue
    const t = ms(e.occurred_at)
    if (t !== null && (best === null || t < best)) best = t
  }
  return best
}

// buildRows merges holds and live task leases. Closed holds older than the window
// are dropped so the list stays about the timeline being shown.
export function buildRows(holds: Hold[], snap: GPUSchedulerSnapshot | null, now: number, keepClosedMs = 24 * 3600e3, userNames: Record<string, string> = {}): LeaseRow[] {
  const cardIndex = new Map<string, number>()
  for (const c of snap?.cards ?? []) cardIndex.set(c.gpu_uuid, c.gpu_index)
  const rows: LeaseRow[] = []
  for (const h of holds) {
    const end = ms(h.ended_at) ?? ms(h.deadline_at)
    const terminal = h.state === 'closed' || h.state === 'failed' || h.state === 'cancelled'
    if (terminal && (ms(h.ended_at) ?? 0) < now - keepClosedMs) continue
    rows.push({
      id: h.hold_id, kind: 'slot', purpose: h.purpose || h.holder_app_id, app: h.holder_app_id, applicant: userNames[h.requested_by] || h.requested_by,
      createdByAdmin: h.created_by_admin, cardIndex: cardIndex.get(h.gpu_uuid) ?? null, gpuUUID: h.gpu_uuid,
      status: h.state, start: ms(h.start_at) ?? now, end: terminal ? end : ms(h.deadline_at),
      budget: h.budget_mib, peak: h.observed_peak_mib, measured: h.budget_measured, blocking: h.blocking_reason, version: h.version, hold: h,
    })
  }
  const events = snap?.recent_events ?? []
  for (const l of snap?.active_leases ?? []) {
    const status = shortStatus(l.state)
    if (!status) continue
    const gpu = l.gpu_uuid || l.gpu_uuids[0] || ''
    rows.push({
      id: l.lease_id, kind: 'short', purpose: l.holder_task_id || l.lease_id, app: l.holder_app_id, applicant: l.holder_app_id,
      createdByAdmin: false, cardIndex: gpu ? (cardIndex.get(gpu) ?? null) : null, gpuUUID: gpu, status,
      start: firstSeen(events, l.lease_id) ?? now, end: null, budget: l.peak_budget_mib, peak: null, measured: false,
      blocking: l.blocking_reason, version: l.version, lease: l,
    })
  }
  const order: Record<RowStatus, number> = { ending: 0, waiting: 1, active: 2, running: 3, queued: 4, scheduled: 5, failed: 6, cancelled: 7, closed: 8 }
  return rows.sort((a, b) => order[a.status] - order[b.status] || a.start - b.start)
}

// tone: >90% of budget warns, >100% is danger. Exclusive holds only warn (budget is informational).
export function rowTone(r: LeaseRow): '' | 'warn' | 'danger' {
  if (r.peak === null || r.budget <= 0) return ''
  const ratio = r.peak / r.budget
  return ratio > 1 ? 'danger' : ratio >= 0.9 ? 'warn' : ''
}

export function suggestBudget(peakMiB: number): number {
  return Math.ceil(peakMiB * 1.2)
}

export function windowsOverlap(aStart: number, aEnd: number | null, bStart: number, bEnd: number | null): boolean {
  if (aEnd !== null && aEnd <= bStart) return false
  if (bEnd !== null && bEnd <= aStart) return false
  return true
}

// conflictsOn lists open holds on a card that overlap a proposed window.
export function conflictsOn(rows: LeaseRow[], gpuUUID: string, start: number, end: number | null, excludeId = ''): LeaseRow[] {
  return rows.filter(r => r.kind === 'slot' && r.id !== excludeId && r.gpuUUID === gpuUUID &&
    ['scheduled', 'waiting', 'active', 'ending'].includes(r.status) && windowsOverlap(r.start, r.end, start, end))
}

export interface TimelineRange { key: 'today' | 'week'; label: string; start: number; span: number; tick: number }

export function timelineRange(key: 'today' | 'week', now: number): TimelineRange {
  const d = new Date(now)
  d.setHours(0, 0, 0, 0)
  const day = 24 * 3600e3
  return key === 'today'
    ? { key, label: '今天', start: d.getTime(), span: day, tick: 2 * 3600e3 }
    : { key, label: '未来 7 天', start: d.getTime(), span: 7 * day, tick: day }
}

// barGeometry returns left/width percentages inside the range, or null when outside.
export function barGeometry(r: LeaseRow, range: TimelineRange, now: number): { left: number; width: number; openEnd: boolean } | null {
  const vS = range.start, vE = range.start + range.span
  const end = r.end ?? (r.kind === 'short' ? Math.max(now, r.start + 60e3) : Infinity)
  if (end <= vS || r.start >= vE) return null
  const pct = (t: number) => (Math.max(vS, Math.min(vE, t)) - vS) / range.span * 100
  const left = pct(r.start)
  const right = end === Infinity ? 100 : pct(end)
  return { left, width: Math.max(0.4, right - left), openEnd: r.end === null && r.kind === 'slot' && ['active', 'scheduled', 'waiting'].includes(r.status) }
}

export function rowEvents(events: GPUSchedulerEvent[], id: string): GPUSchedulerEvent[] {
  return events.filter(e => e.entity_id === id).sort((a, b) => (ms(a.occurred_at) ?? 0) - (ms(b.occurred_at) ?? 0))
}

export const REASON_LABELS: Record<string, string> = {
  HOLD_CREATED: '申请', HOLD_BARRIER: '预约屏障', HOLD_ACTIVE: '生效', HOLD_DEADLINE: '截止终止', HOLD_RELEASED: '释放',
  HOLD_CANCELLED: '取消预约', HOLD_CLOSED: '回收完成', HOLD_FORCE_CLEAR: '强制清场', HOLD_ADMIN_PATCHED: '管理员调整',
  HOLD_NOT_STARTED_BEFORE_DEADLINE: '未生效即失败', LEASE_ADMIN_PATCHED: '管理员调整', LEASE_ADMIN_TERMINATED: '管理员释放',
  LEASE_ADMIN_DEADLINE: '截止终止', LEASE_FORCE_CLEARED_BY_HOLD: '被独占租约强制清场',
}

export const BLOCKING_LABELS: Record<string, string> = {
  card_busy_other_apps: '卡上仍有其他应用的在途任务',
  card_held_exclusive: '卡已被独占租约占用',
  holder_pinned_to_held_card: '持有应用只落到时段卡',
}
