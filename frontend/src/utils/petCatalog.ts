// 递归从目录响应里抽取同时含官方 name 与指定 ID 键的物品，按 ID 去重，保持目录原始顺序。
export interface CatalogOption { name: string; id: string; gold?: number; description?: string; icon?: string }
export function extractCatalogItems(value: unknown, idKey: string): CatalogOption[] {
  const result: CatalogOption[] = []
  const seen = new Set<string>()
  const walk = (node: unknown) => {
    if (Array.isArray(node)) { node.forEach(walk); return }
    if (node && typeof node === 'object') {
      const item = node as Record<string, unknown>
      if (typeof item.name === 'string' && item.name.trim() && (typeof item[idKey] === 'string' || typeof item[idKey] === 'number')) {
        const id = String(item[idKey]).trim()
        if (!seen.has(id)) {
          seen.add(id)
          result.push({ name: item.name.trim(), id, gold: typeof item.gold_price === 'number' ? item.gold_price : typeof item.gold === 'number' ? item.gold : Number(item.gold) || undefined, description: typeof item.description === 'string' ? item.description : undefined, icon: typeof item.icon_url === 'string' ? item.icon_url : undefined })
        }
      }
      Object.values(item).forEach(walk)
    }
  }
  walk(value)
  return result
}

export function inventoryStock(value: unknown, matches: (item: Record<string, unknown>) => boolean): number | undefined {
  if (!value || typeof value !== 'object') return
  const item = value as Record<string, unknown>
  if (matches(item)) {
    for (const key of ['stock', 'count', 'quantity', 'balance', 'amount', 'num']) {
      const stock = item[key]
      if ((typeof stock === 'number' || (typeof stock === 'string' && stock.trim())) && Number.isFinite(Number(stock))) return Number(stock)
    }
    return
  }
  for (const child of Object.values(item)) {
    const stock = inventoryStock(child, matches)
    if (stock !== undefined) return stock
  }
}
