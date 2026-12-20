import { expect, it } from 'vitest'
import { decodePlanId, encodePlanId, formatStartMinute, parseStartTime } from './planStart'

it('round trips each minute of the Beijing day through the plan ID and time control', () => {
  for (let minute = 0; minute < 1440; minute++) {
    const id = encodePlanId('schedule', minute)
    expect(parseStartTime(formatStartMinute(minute))).toBe(minute)
    expect(decodePlanId(id)).toMatchObject({ baseId: 'schedule', startMinute: minute })
    expect(encodePlanId(id, 0)).toBe('schedule')
  }
})

it('preserves untouched legacy IDs and ignores malformed suffixes', () => {
  for (const id of ['x', 'x~s0000', 'x~s1440', 'x~s123', 'x~s0630-other']) {
    expect(decodePlanId(id).startMinute).toBe(0)
    expect(encodePlanId(id, 0)).toBe(id)
  }
  expect(encodePlanId('x~s0480~s0600', 0)).toBe('x~s0480~s0000')
  expect(encodePlanId('x~s0480', 555)).toBe('x~s0555')
  expect(parseStartTime('')).toBe(0)
  expect(() => parseStartTime('24:00')).toThrow()
  expect(() => encodePlanId('x', 1440)).toThrow()
})
