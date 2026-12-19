import { lazy, Suspense, useState } from 'react'
import { Button, Modal, Select, Spin } from 'antd'
import { ArrowsAltOutlined, DownOutlined, RightOutlined, SwapOutlined } from '@ant-design/icons'
import {
  label,
  names,
  type Attributes,
  type DetailData,
  type Item,
  type Site,
  type Version,
} from './model'

const Diff = lazy(() => import('./Diff'))

export function formatValue(a: Attributes) {
  if (a.DATA_TYPE === 'NUMBER' && a.PRECISION)
    return 'NUMBER(' + a.PRECISION + (a.SCALE != null ? ', ' + a.SCALE : '') + ')'
  if (a.DATA_TYPE && a.LENGTH && ['VARCHAR2', 'CHAR', 'NVARCHAR2', 'NCHAR', 'RAW'].includes(a.DATA_TYPE))
    return (
      a.DATA_TYPE +
      '(' +
      a.LENGTH +
      (a.CHAR_USED === 'C' ? ' CHAR' : a.CHAR_USED === 'B' ? ' BYTE' : '') +
      ')'
    )
  return (
    a.DATA_TYPE ||
    a.PRIVILEGE ||
    a.CONDITION ||
    a.CONSTRAINT_TYPE ||
    (a.TABLE_NAME ? [a.TABLE_OWNER, a.TABLE_NAME].filter(Boolean).join('.') : '') ||
    a.EXPRESSION_1 ||
    Object.keys(a)
      .filter((k) => /^COLUMN_\d+$/.test(k))
      .sort((x, y) => Number(x.slice(7)) - Number(y.slice(7)))
      .map((k) => a[k])
      .join(', ') ||
    (a.TEMPORARY === 'N' ? '一般資料表' : a.PRESENT === 'YES' ? '存在' : Object.values(a)[0] || '已定義')
  )
}

function Sites({ sites }: { sites: Site[] }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <div className="sites">
        {(open ? sites : sites.slice(0, 4)).map((s) => (
          <span key={s.peer}>
            <b>{s.peer}</b>
            <small>{s.owner}</small>
          </span>
        ))}
      </div>
      {sites.length > 4 && (
        <button className="disclose" onClick={() => setOpen(!open)}>
          {open ? '收合清單' : '查看全部 ' + sites.length + ' 台'}{' '}
          {open ? <DownOutlined /> : <RightOutlined />}
        </button>
      )}
    </>
  )
}

function valueAt(a: Attributes, k: string) {
  if (!Object.hasOwn(a, k)) return '未設定'
  if (k === 'NULLABLE') return a[k] === 'Y' ? '允許 NULL' : '禁止 NULL'
  return a[k]
}

export function VersionCard({
  version,
  index,
  changed,
}: {
  version: Version
  index: number
  changed: string[]
}) {
  return (
    <section className="version">
      <div className="version-top">
        <b>定義 {index + 1}</b>
        <span>{version.sites.length} 台</span>
      </div>
      <div className="type-value">{formatValue(version.definition)}</div>
      {changed.map((k) => (
        <div className="attribute" key={k}>
          <span>{names[k] || k}</span>
          <code>{valueAt(version.definition, k)}</code>
        </div>
      ))}
      <div className="site-label">資料庫 / 實際 Schema</div>
      <Sites sites={version.sites} />
    </section>
  )
}

function json(a: Attributes) {
  return JSON.stringify(a, Object.keys(a).sort(), 2)
}
function FullDiff({ versions, close }: { versions: Version[]; close: () => void }) {
  const [left, setLeft] = useState(0),
    [right, setRight] = useState(1)
  const options = versions.map((v, i) => ({
    label: '定義 ' + (i + 1) + ' · ' + v.sites.length + ' 台',
    value: i,
  }))
  return (
    <Modal open width="92vw" title="並排比對完整定義" footer={null} onCancel={close}>
      <div className="selectors">
        <Select
          aria-label="左側定義"
          value={left}
          options={options.map((o) => ({ ...o, disabled: o.value === right }))}
          onChange={setLeft}
        />
        <Button
          aria-label="交換左右"
          icon={<SwapOutlined />}
          onClick={() => {
            setLeft(right)
            setRight(left)
          }}
        />
        <Select
          aria-label="右側定義"
          value={right}
          options={options.map((o) => ({ ...o, disabled: o.value === left }))}
          onChange={setRight}
        />
      </div>
      <Suspense fallback={<Spin />}>
        <Diff left={json(versions[left].definition)} right={json(versions[right].definition)} />
      </Suspense>
    </Modal>
  )
}

export function Detail({
  item,
  data,
  children,
  onPick,
}: {
  item: Item
  data?: DetailData
  children: Item[]
  onPick: (item: Item) => void
}) {
  const [modal, setModal] = useState(false)
  const branch = ['TABLE', 'CATEGORY', 'OWNER'].includes(item.kind)
  return (
    <>
      <div className="crumbs">
        {[...item.path, item].map((c) => (
          <span key={c.id}>{label(c)}</span>
        ))}
      </div>
      <div className="detail-heading">
        <div>
          <div className="eyebrow">{item.kind === 'CATEGORY' ? '物件類別' : names[item.kind]}</div>
          <h2>{label(item)}</h2>
        </div>
        {data && data.versions.length > 1 && (
          <Button type="primary" icon={<ArrowsAltOutlined />} onClick={() => setModal(true)}>
            並排比對
          </Button>
        )}
      </div>
      {branch && (
        <>
          <div className="summary">
            {item.changed ? item.changed + ' 個物件有差異' : '全部相同'} · 共 {item.total} 個物件
            {item.hasObject ? '（含本身）' : ''}
          </div>
          {children.length > 0 && (
            <div className="child-list">
              {children.slice(0, 10).map((c) => (
                <button key={c.id} onClick={() => onPick(c)}>
                  {label(c)}{' '}
                  <span>
                    {c.changed ? c.changed + ' 項差異' : '相同'} <RightOutlined />
                  </span>
                </button>
              ))}
            </div>
          )}
        </>
      )}
      {item.hasObject && !data && <Spin />}
      {data && (
        <>
          {branch && <h3>本身的定義</h3>}
          <div className="summary">
            {data.versions.length} 種定義　·　{data.versions.reduce((sum, v) => sum + v.sites.length, 0)}{' '}
            台存在　·　{data.missing.length} 台缺少
          </div>
          {data.missing.length > 0 && (
            <section className="absent">
              <strong>缺少此物件的資料庫</strong>
              <Sites sites={data.missing} />
            </section>
          )}
          <div className="versions">
            {data.versions.map((v, i) => (
              <VersionCard key={i} version={v} index={i} changed={data.changed} />
            ))}
          </div>
          {data.versions.length > 0 && (
            <details>
              <summary>完整定義（JSON）</summary>
              {data.versions.map((v, i) => (
                <div key={i}>
                  <b>定義 {i + 1}</b>
                  <pre>{json(v.definition)}</pre>
                </div>
              ))}
            </details>
          )}
          {modal && <FullDiff versions={data.versions} close={() => setModal(false)} />}
        </>
      )}
    </>
  )
}
