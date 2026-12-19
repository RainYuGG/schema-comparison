export type Group = {
  name: string
  run: number
  status: string
  time: string
  stale: boolean
  ready: boolean
  peers: string[]
}
export type Crumb = { id: string; name: string; kind: string }
export type Item = Crumb & {
  owner: string
  table: string
  qualifier?: string
  total: number
  changed: number
  missing: number
  different: number
  selfMissing: boolean
  selfDifferent: boolean
  path: Crumb[]
  hasObject: boolean
}
export type Page = { nodes: Item[]; next?: number }
export type Site = { peer: string; owner: string }
export type Attributes = Record<string, string>
export type Version = { definition: Attributes; sites: Site[] }
export type DetailData = { versions: Version[]; missing: Site[]; changed: string[] }

export const names: Record<string, string> = {
  OWNER: 'Schema',
  TABLE: '資料表',
  INDEX: '索引',
  GRANT: '物件權限',
  SYNONYM: '同義詞',
  COLUMN: '欄位',
  CONSTRAINT: '限制條件',
  DATA_TYPE: '資料型別',
  LENGTH: '長度',
  CHAR_USED: '長度單位',
  PRECISION: '精度',
  SCALE: '小數位數',
  DEFAULT: '預設值',
  NULLABLE: '允許空值',
  COLUMN_POSITION: '欄位順序',
  CONDITION: '檢查條件',
  TABLE_NAME: '目標物件',
  TABLE_OWNER: '目標 Schema',
}
export function label(item: Crumb) {
  if (item.kind === 'CATEGORY') return names[item.name] || item.name
  if (
    item.kind === 'GRANT' &&
    'qualifier' in item &&
    typeof item.qualifier === 'string' &&
    item.qualifier.startsWith('[')
  ) {
    const [, grantor, grantee, privilege] = JSON.parse(item.qualifier)
    return item.name + ' · ' + privilege + ' · ' + grantor + ' → ' + grantee
  }
  return item.name
}

export async function request<T>(url: string, signal: AbortSignal): Promise<T> {
  const response = await fetch('/api/v1/' + url, { signal, cache: 'no-store' })
  if (!response.ok)
    throw Error(
      response.status === 409
        ? '已有新快照，請重新整理以免混用不同版本。'
        : '無法讀取報表，請確認連線後重試。',
    )
  return response.json()
}

export function reader(group: Group, peers: string[], signal: AbortSignal) {
  return <T>(endpoint: string, params: Record<string, string> = {}) => {
    const q = new URLSearchParams({ group: group.name, run_id: String(group.run), ...params })
    if (peers.length !== group.peers.length) for (const peer of peers) q.append('peer', peer)
    return request<T>(endpoint + '?' + q, signal)
  }
}
