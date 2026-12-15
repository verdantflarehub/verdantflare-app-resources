import { test } from 'node:test'
import assert from 'node:assert/strict'
import { barGeometry, buildRows, conflictsOn, isHoldsResponse, missingPeakLabel, rowTone, suggestBudget, timelineRange, windowsOverlap } from '../src/leases.ts'
import type { Hold } from '../src/leases.ts'

const now = Date.parse('2026-12-13T12:00:00Z')
const hold = (over: Partial<Hold>): Hold => ({
  hold_id: 'h1', node_uid: 'n', gpu_uuid: 'GPU-0', holder_app_id: 'world-stage-ue5', purpose: '实时片场', requested_by: 'Mengsk',
  created_by_admin: false, config_key: 'rev|off', start_at: '2026-12-13T10:00:00Z', deadline_at: null, budget_mib: 29492,
  budget_measured: false, observed_peak_mib: null, state: 'active', blocking_reason: 'none', activated_at: '2026-12-13T10:00:00Z',
  ended_at: null, version: 2, created_at: '2026-12-13T09:59:00Z', updated_at: '2026-12-13T10:00:00Z', ...over,
})
const snap = {
  station_id: 's', app_gpu_quota: 12, cutover_completed: true, generated_at: '2026-12-13T12:00:00Z',
  cards: [{ gpu_uuid: 'GPU-0', gpu_index: 0 }, { gpu_uuid: 'GPU-1', gpu_index: 1 }],
  active_leases: [
    { lease_id: 'l1', state: 'running', holder_app_id: 'app-video', holder_task_id: 'h3-task', gpu_uuids: ['GPU-1'], peak_budget_mib: 29696, version: 3, blocking_reason: 'none' },
    { lease_id: 'l2', state: 'released', holder_app_id: 'app-video', holder_task_id: 'old', gpu_uuids: ['GPU-1'], peak_budget_mib: 1, version: 1, blocking_reason: 'none' },
  ],
  residencies: [],
  recent_events: [{ event_id: 1, entity_id: 'l1', occurred_at: '2026-12-13T11:30:00Z', gpu_index: 1 }],
} as any

test('holds response validation', () => {
  assert.equal(isHoldsResponse({ result: { holds: [hold({})] }, viewer_can_manage: true }), true)
  assert.equal(isHoldsResponse({ result: { holds: [{ hold_id: 1 }] }, viewer_can_manage: true }), false)
  assert.equal(isHoldsResponse({ result: {}, viewer_can_manage: false }), false)
})

test('rows merge holds and live task leases with card index and start', () => {
  const rows = buildRows([hold({}), hold({ hold_id: 'old', state: 'closed', ended_at: '2026-12-11T00:00:00Z' })], snap, now)
  assert.deepEqual(rows.map(r => r.id), ['h1', 'l1'])
  const short = rows.find(r => r.id === 'l1')!
  assert.equal(short.kind, 'short')
  assert.equal(short.cardIndex, 1)
  assert.equal(short.status, 'running')
  assert.equal(short.start, Date.parse('2026-12-13T11:30:00Z'))
  assert.equal(rows[0].cardIndex, 0)
  assert.equal(rows[0].end, null)
})

test('budget tone, suggestion and overlap', () => {
  const [r] = buildRows([hold({ observed_peak_mib: 27000 })], snap, now)
  assert.equal(rowTone(r), 'warn')
  assert.equal(rowTone({ ...r, peak: 30000 }), 'danger')
  assert.equal(rowTone({ ...r, peak: null }), '')
  assert.equal(suggestBudget(21180), 25416)
  assert.equal(windowsOverlap(0, 10, 10, 20), false)
  assert.equal(windowsOverlap(0, null, 100, 200), true)
  const rows = buildRows([hold({})], snap, now)
  assert.equal(conflictsOn(rows, 'GPU-0', now, now + 3600e3).length, 1)
  assert.equal(conflictsOn(rows, 'GPU-1', now, now + 3600e3).length, 0)
})

test('timeline geometry keeps open-ended holds to the right edge', () => {
  const range = timelineRange('today', now)
  const [r] = buildRows([hold({})], snap, now)
  const g = barGeometry(r, range, now)!
  assert.ok(g.left > 0 && g.left < 100)
  assert.equal(Math.round(g.left + g.width), 100)
  assert.equal(g.openEnd, true)
  const week = timelineRange('week', now)
  assert.equal(week.span, 7 * 24 * 3600e3)
  const future = buildRows([hold({ start_at: '2026-12-25T10:00:00Z', state: 'scheduled' })], snap, now).find(x => x.id === 'h1')!
  assert.equal(barGeometry(future, range, now), null)
})

test('applicant shows the Core-resolved username, falling back to the ID', () => {
  const id = '01900000-0000-7000-8000-000000000002'
  const [named] = buildRows([hold({ requested_by: id })], snap, now, undefined, { [id]: 'mengsk' })
  assert.equal(named.applicant, 'mengsk')
  const [raw] = buildRows([hold({ requested_by: id })], snap, now)
  assert.equal(raw.applicant, id)
})

test('missing peak distinguishes historical budget measurements from short leases', () => {
  const [measured] = buildRows([hold({ budget_measured: true })], null, now)
  const [manual] = buildRows([hold({})], null, now)
  const [short] = buildRows([], snap, now)
  assert.deepEqual(missingPeakLabel(measured), { sub: '暂无实测峰值', cls: '' })
  assert.deepEqual(missingPeakLabel(manual), { sub: '预算未经实测', cls: 'warn-text' })
  assert.deepEqual(missingPeakLabel(short), { sub: '实测：未提供', cls: '' })
})
