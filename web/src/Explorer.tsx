import { useEffect, useRef, useState, type Key } from 'react'
import { Alert, Button, Empty, Input, Spin, Switch, Tree, Tooltip } from 'antd'
import type { DataNode } from 'antd/es/tree'
import {
  ApartmentOutlined,
  CheckCircleOutlined,
  ColumnWidthOutlined,
  DatabaseOutlined,
  DownOutlined,
  FileSearchOutlined,
  FolderOpenOutlined,
  KeyOutlined,
  SearchOutlined,
  TableOutlined,
  UnorderedListOutlined,
  VerticalAlignMiddleOutlined,
} from '@ant-design/icons'
import { Detail, formatValue } from './Detail'
import { label, reader, type DetailData, type Item, type Group, type Page } from './model'

const kinds: Record<string, React.ReactNode> = {
  OWNER: <DatabaseOutlined />,
  TABLE: <TableOutlined />,
  CATEGORY: <FolderOpenOutlined />,
  COLUMN: <ColumnWidthOutlined />,
  INDEX: <UnorderedListOutlined />,
  CONSTRAINT: <KeyOutlined />,
}
function branch(n: Item) {
  return ['TABLE', 'CATEGORY', 'OWNER'].includes(n.kind)
}
function badge(n: Item) {
  if (!n.changed)
    return (
      <span className="same">
        <CheckCircleOutlined /> 相同
      </span>
    )
  if (branch(n)) return <span className="badge warn">{n.changed} 項差異</span>
  return (
    <>
      {n.selfMissing && <span className="badge red">缺少</span>}
      {n.selfDifferent && <span className="badge warn">不同</span>}
    </>
  )
}

export function Explorer({
  group,
  peers,
  reload,
}: {
  group: Group
  peers: string[]
  reload: () => void
}) {
  const [controller] = useState(() => new AbortController())
  const [read] = useState(() => reader(group, peers, controller.signal))
  const [pages, setPages] = useState<Record<string, Page>>({})
  const [details, setDetails] = useState<Record<string, DetailData>>({})
  const [selected, choose] = useState<Item>()
  const [expanded, setExpanded] = useState<Key[]>([])
  const [diff, setDiff] = useState(false)
  const [error, setError] = useState('')
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<Page>()
  const [loading, setLoading] = useState(false)
  const pending = useRef(new Map<string, Promise<Page>>())
  const cache = useRef(new Map<string, Page>())
  const navigation = useRef(0)
  const searchVersion = useRef(0)
  const treeBox = useRef<HTMLDivElement>(null)
  const fail = (e: Error) => {
    if (!controller.signal.aborted) setError(e.message)
  }

  function load(id: string, cursor = 0): Promise<Page> {
    if (pending.current.has(id)) return pending.current.get(id)!
    if (!cursor && cache.current.has(id)) return Promise.resolve(cache.current.get(id)!)
    const promise = read<Page>('tree', { parent: id, cursor: String(cursor) })
      .then((p) => {
        if (cursor) {
          const all = [...(cache.current.get(id)?.nodes || []), ...p.nodes]
          // A search hit can already be pinned ahead of its normal page.
          p.nodes = [...new Map(all.map((n) => [n.id, n])).values()]
        }
        cache.current.set(id, p)
        setPages((prev) => ({ ...prev, [id]: p }))
        return p
      })
      .finally(() => pending.current.delete(id))
    pending.current.set(id, promise)
    return promise
  }
  function expand(...ids: string[]) {
    setExpanded((prev) => Array.from(new Set([...prev, ...ids])))
  }
  function inspect(n: Item) {
    choose(n)
    if (n.hasObject && !details[n.id])
      read<DetailData>('objects/' + n.id)
        .then((d) => setDetails((prev) => ({ ...prev, [n.id]: d })))
        .catch(fail)
  }
  async function navigate(n: Item) {
    const seq = ++navigation.current
    inspect(n)
    if (!branch(n)) {
      expand(...n.path.map((p) => p.id), n.id)
      return
    }
    expand(...n.path.map((p) => p.id), n.id)
    const p = await load(n.id)
    if (seq !== navigation.current || controller.signal.aborted) return
    const changed = p.nodes.filter((v) => v.changed)
    if (n.kind === 'TABLE') {
      const cats = changed.filter((c) => c.kind === 'CATEGORY')
      expand(...cats.map((c) => c.id))
      await Promise.all(cats.map((c) => load(c.id)))
    }
  }
  async function init() {
    const root = await load('')
    if (navigation.current) return
    const changed = root.nodes.filter((n) => n.changed)
    expand(...changed.map((n) => n.id))
    for (const n of changed) load(n.id).catch(fail)
  }
  useEffect(() => {
    init().catch(fail)
    return () => controller.abort()
  }, [])
  async function search(q: string, cursor: number, seq: number) {
    try {
      const p = await read<Page>('search', { q, cursor: String(cursor) })
      if (seq !== searchVersion.current) return
      setResults((prev) => (cursor ? { ...p, nodes: [...(prev?.nodes || []), ...p.nodes] } : p))
    } catch (e) {
      if (seq === searchVersion.current) fail(e as Error)
    }
  }
  useEffect(() => {
    const seq = ++searchVersion.current
    setResults(undefined)
    if (!query.trim()) return
    const timer = setTimeout(() => search(query.trim(), 0, seq), 220)
    return () => clearTimeout(timer)
  }, [query])
  async function locate(n: Item) {
    const seq = ++navigation.current
    setLoading(true)
    try {
      const ids: string[] = []
      let parent = ''
      for (const target of [...n.path, n]) {
        let p = await load(parent)
        if (!p.nodes.some((v) => v.id === target.id)) {
          const hit = await read<Page>('tree', { parent, focus: target.id })
          if (seq !== navigation.current) return
          if (!hit.nodes.length) throw Error('找不到這個物件，請重新整理。')
          const key = parent
          p = cache.current.get(key) || p
          if (!p.nodes.some((v) => v.id === target.id)) {
            p = { ...p, nodes: [...hit.nodes, ...p.nodes] }
            cache.current.set(key, p)
            setPages((prev) => ({ ...prev, [key]: p }))
          }
        }
        if (seq !== navigation.current) return
        const hit = p.nodes.find((v) => v.id === target.id)
        if (hit && !hit.changed && parent) ids.push('same' + parent)
        ids.push(target.id)
        parent = target.id
      }
      setQuery('')
      if (!n.changed) setDiff(false)
      expand(...ids)
      await navigate(n)
      setTimeout(
        () =>
          treeBox.current
            ?.querySelector('.ant-tree-node-selected')
            ?.scrollIntoView({ block: 'nearest' }),
        180,
      )
    } finally {
      setLoading(false)
    }
  }

  function action(key: string, title: string, onClick: () => void): DataNode {
    return {
      key,
      isLeaf: true,
      selectable: false,
      title: (
        <button className="disclose" onClick={onClick}>
          {title}
        </button>
      ),
    }
  }
  const byID = new Map<string, Item>()
  function makeNode(n: Item): DataNode {
    byID.set(n.id, n)
    const d = details[n.id]
    let children: DataNode[] | undefined
    if (branch(n) && pages[n.id] && expanded.includes(n.id)) children = build(n.id)
    else if (!branch(n) && d) {
      children = d.versions.map((v, i) =>
        action(n.id + '-' + i, formatValue(v.definition) + ' · ' + v.sites.length + ' 台', () =>
          inspect(n),
        ),
      )
      if (d.missing.length)
        children.push(action(n.id + '-missing', '缺少 · ' + d.missing.length + ' 台', () => inspect(n)))
    }
    return {
      key: n.id,
      children,
      isLeaf: branch(n) ? children?.length === 0 : !n.changed,
      title: (
        <span className={'row ' + n.kind}>
          <i>{kinds[n.kind] || <FileSearchOutlined />}</i>
          <span className="item-label" title={label(n)}>
            {label(n)}
          </span>
          {n.kind === 'CATEGORY' && <small>{n.total}</small>}
          {badge(n)}
        </span>
      ),
    }
  }
  function build(id: string): DataNode[] {
    const page = pages[id]
    if (!page) return []
    const same = page.nodes.filter((n) => !n.changed)
    const changed = page.nodes.filter((n) => n.changed)
    const list = changed.map(makeNode)
    if (!diff && same.length) {
      if (id && same.length > 1 && same[0].path.at(-1)?.kind !== 'TABLE') {
        list.push({
          key: 'same' + id,
          title: (
            <span className="fold">
              <CheckCircleOutlined /> 相同項目（{same.length}
              {page.next ? '＋' : ''}）
            </span>
          ),
          children: same.map(makeNode),
        })
      } else list.push(...same.map(makeNode))
    }
    if (page.next && (!diff || changed.length === page.nodes.length))
      list.push(action('more' + id, '載入更多', () => load(id, page.next).catch(fail)))
    return list
  }
  const nodes = build('')
  const root = pages['']?.nodes
  const show = selected && (!diff || selected.changed) ? selected : undefined
  const table =
    selected?.path.find((c) => c.kind === 'TABLE') || (selected?.kind === 'TABLE' ? selected : undefined)
  const parent =
    table && selected ? pages[selected.path[0].id]?.nodes.find((n) => n.id === table.id) : undefined
  return (
    <>
      {error && (
        <Alert
          showIcon
          type="error"
          message={error}
          action={<Button onClick={reload}>重新整理</Button>}
        />
      )}
      <div className="workspace">
        <aside className="panel">
          <div className="tools">
            <div className="tree-heading">
              <h2>結構瀏覽</h2>
              <label>
                只看差異 <Switch size="small" checked={diff} onChange={setDiff} />
              </label>
              <Tooltip title="展開目前表的差異">
                <Button
                  type="text"
                  disabled={!parent}
                  aria-label="展開目前表的差異"
                  icon={<ApartmentOutlined />}
                  onClick={() => parent && navigate(parent).catch(fail)}
                />
              </Tooltip>
              <Tooltip title="全部收合">
                <Button
                  type="text"
                  aria-label="全部收合"
                  icon={<VerticalAlignMiddleOutlined />}
                  onClick={() => {
                    navigation.current++
                    setExpanded([])
                  }}
                />
              </Tooltip>
            </div>
            <Input
              allowClear
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              prefix={<SearchOutlined />}
              placeholder="搜尋資料表、欄位或索引"
              aria-label="搜尋物件"
            />
          </div>
          <div className="tree-body" ref={treeBox}>
            {query.trim() ? (
              !results || loading ? (
                <Spin />
              ) : results.nodes.length ? (
                <div className="results">
                  {results.nodes.map((n) => (
                    <button key={n.id} onClick={() => locate(n).catch(fail)}>
                      <small>{n.path.map(label).join(' / ')}</small>
                      {n.name} {badge(n)}
                    </button>
                  ))}
                  {results.next && (
                    <Button onClick={() => search(query.trim(), results.next!, searchVersion.current)}>
                      更多結果
                    </Button>
                  )}
                </div>
              ) : (
                <Empty description="找不到符合的物件" />
              )
            ) : !root ? (
              !error && <Spin />
            ) : !nodes.length ? (
              <Empty description="所選資料庫沒有差異" />
            ) : (
              <Tree
                blockNode
                virtual={false}
                showLine={{ showLeafIcon: false }}
                switcherIcon={<DownOutlined />}
                treeData={nodes}
                expandedKeys={expanded}
                selectedKeys={show ? [show.id] : []}
                onExpand={(keys, info) => {
                  if (!info.expanded) navigation.current++
                  setExpanded(keys)
                  const n = byID.get(String(info.node.key))
                  if (n && info.expanded) {
                    if (n.kind === 'TABLE') navigate(n).catch(fail)
                    else if (branch(n)) load(n.id).catch(fail)
                    else inspect(n)
                  }
                }}
                onSelect={(_, info) => {
                  const key = String(info.node.key),
                    n = byID.get(key)
                  if (n) navigate(n).catch(fail)
                  else if (key.startsWith('same'))
                    setExpanded((prev) =>
                      prev.includes(key) ? prev.filter((x) => x !== key) : [...prev, key],
                    )
                }}
              />
            )}
          </div>
        </aside>
        <main className="panel detail">
          {show ? (
            <Detail
              key={show.id}
              item={show}
              data={details[show.id]}
              children={(pages[show.id]?.nodes || []).filter((n) => !diff || n.changed)}
              onPick={(n) => locate(n).catch(fail)}
            />
          ) : (
            <section className="overview">
              <div className="eyebrow">
                {group.name}　/　{peers.length} 台資料庫
              </div>
              <h2>結構差異總覽</h2>
              {!root ? (
                !error && <Spin />
              ) : (
                <>
                  <p className="summary">從左側展開資料表，或選擇下方的 Schema 查看差異。</p>
                  <div className="overview-head">
                    <span>Schema</span>
                    <span>缺少</span>
                    <span>定義不同</span>
                    <span>差異總數</span>
                  </div>
                  {root
                    .filter((n) => !diff || n.changed)
                    .map((n) => (
                      <button
                        className="overview-row"
                        key={n.id}
                        onClick={() => navigate(n).catch(fail)}
                      >
                        <strong>
                          <DatabaseOutlined /> {n.name}
                        </strong>
                        <span className={n.missing ? 'red' : ''}>{n.missing}</span>
                        <span className={n.different ? 'warn' : ''}>{n.different}</span>
                        <b>{n.changed || '全部相同'}</b>
                      </button>
                    ))}
                  {!root.some((r) => r.changed) ? (
                    <Empty description="所選資料庫的結構一致" />
                  ) : (
                    <p className="summary">同一物件即使同時缺少且定義不同，差異總數也只計一次。</p>
                  )}
                  {pages[''].next && (
                    <Button onClick={() => load('', pages[''].next).catch(fail)}>載入更多 Schema</Button>
                  )}
                </>
              )}
            </section>
          )}
        </main>
      </div>
    </>
  )
}
