const dayMinutes = 24 * 60

// 与 Drae 和调度器共用的计划 ID 约定。只解析最末尾的有效分钟数，旧 ID 原样保留。
export function decodePlanId(id: string) {
  const match = /~s([0-9]{4})$/.exec(id)
  if (match && match.index > 0 && Number(match[1]) < dayMinutes) {
    return { baseId: id.slice(0, match.index), startMinute: Number(match[1]), encoded: true }
  }
  return { baseId: id, startMinute: 0, encoded: false }
}

export function encodePlanId(id: string, minute: number) {
  if (!Number.isInteger(minute) || minute < 0 || minute >= dayMinutes) throw new RangeError('开始判断时间须为 00:00 到 23:59')
  const decoded = decodePlanId(id)
  if (minute === decoded.startMinute) return id
  // 外部导入的 ID 如果存在多层后缀，设置 00:00 时需要显式保留最后一层。
  if (minute === 0 && !decodePlanId(decoded.baseId).encoded) return decoded.baseId
  return `${decoded.baseId}~s${String(minute).padStart(4, '0')}`
}

export function formatStartMinute(minute: number) {
  return [Math.floor(minute / 60), minute % 60].map(part => String(part).padStart(2, '0')).join(':')
}

export function parseStartTime(value: string) {
  if (value === '') return 0
  if (!/^([01][0-9]|2[0-3]):[0-5][0-9]$/.test(value)) throw new RangeError('请输入有效的开始判断时间')
  return Number(value.slice(0, 2)) * 60 + Number(value.slice(3))
}
