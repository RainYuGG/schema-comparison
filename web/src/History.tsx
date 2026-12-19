import { useEffect, useState } from 'react'
import { Alert, Empty, Segmented, Spin, Tag } from 'antd'
import { request } from './model'
import './history.css'

type Run = {
  id: number
  time: string
  status: string
  matched: number
  missing: number
  different: number
}
type Peer = { peer: string; status: string; seconds: number | null; objects: number; error: string }
type Data = { runs: Run[]; peers: Peer[] }
const date = new Intl.DateTimeFormat('zh-TW', {
  timeZone: 'Asia/Taipei',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
})
const states: Record<string, string> = {
  SUCCESS: '成功',
  FAILED: '失敗',
  RUNNING: '收集中',
  PENDING: '等待中',
}
function Status({ value }: { value: string }) {
  return (
    <Tag color={value === 'FAILED' ? 'red' : value === 'SUCCESS' ? 'green' : 'blue'}>
      {states[value] || value}
    </Tag>
  )
}

export function History({ group }: { group: string }) {
  const [days, setDays] = useState(30)
  return (
    <div className="history">
      <div className="history-title">
        <span>全群組 · 台北時間</span>
        <Segmented
          value={days}
          onChange={setDays}
          options={[7, 30, 90].map((value) => ({ label: '近 ' + value + ' 天', value }))}
        />
      </div>
      <Results key={days} group={group} days={days} />
    </div>
  )
}

function Results({ group, days }: { group: string; days: number }) {
  const [data, setData] = useState<Data>()
  const [error, setError] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    request<Data>('history?group=' + encodeURIComponent(group) + '&days=' + days, controller.signal)
      .then(setData)
      .catch(() => {
        if (!controller.signal.aborted) setError(true)
      })
    return () => controller.abort()
  }, [group, days])
  if (error) return <Alert type="error" showIcon message="無法讀取收集紀錄，請重新整理。" />
  if (!data) return <Spin />
  const { runs, peers } = data
  if (!runs.length) return <Empty description="期間內沒有收集紀錄" />
  const latest = runs[0]
  const peak = runs.reduce((max, r) => Math.max(max, r.missing, r.different), 1)
  const count = (n: number, kind: string) => (
    <td>
      <span className="measure">
        <i className={kind} style={{ width: (100 * n) / peak + '%' }} />
        {n.toLocaleString()}
      </span>
    </td>
  )
  return (
    <>
      {latest.status === 'FAILED' && (
        <Alert
          showIcon
          type="error"
          message="最近一次收集失敗，未發布快照。請檢查站點錯誤與收集器日誌。"
        />
      )}
      <div className="history-grid">
        <section>
          <h2>
            比對趨勢 <small>{runs.length} 次收集</small>
          </h2>
          <p>若物件同時缺少且定義不同，趨勢只計入「缺少」。</p>
          <div className="history-scroll">
            <table aria-label="比對趨勢">
              <thead>
                <tr>
                  <th>開始時間</th>
                  <th>狀態</th>
                  <th>相同</th>
                  <th>缺少</th>
                  <th>定義不同</th>
                </tr>
              </thead>
              <tbody>
                {runs.map((r) => (
                  <tr key={r.id}>
                    <td>{date.format(new Date(r.time))}</td>
                    <td>
                      <Status value={r.status} />
                    </td>
                    {r.status === 'SUCCESS' ? (
                      <>
                        <td>{r.matched.toLocaleString()}</td>
                        {count(r.missing, 'history-missing')}
                        {count(r.different, 'history-different')}
                      </>
                    ) : (
                      <td colSpan={3}>尚無完整結果</td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
        <section>
          <h2>
            最近一次收集 <small>{peers.length} 台資料庫</small>
          </h2>
          <p>{date.format(new Date(latest.time))} 開始，失敗站點優先顯示。</p>
          <div className="history-scroll">
            <table aria-label="站點狀態">
              <thead>
                <tr>
                  <th>資料庫</th>
                  <th>狀態</th>
                  <th>耗時（秒）</th>
                  <th>物件數</th>
                  <th>錯誤訊息</th>
                </tr>
              </thead>
              <tbody>
                {peers.map((p) => (
                  <tr key={p.peer}>
                    <td>{p.peer}</td>
                    <td>
                      <Status value={p.status} />
                    </td>
                    <td>{p.seconds?.toFixed(2) ?? '—'}</td>
                    <td>{p.objects.toLocaleString()}</td>
                    <td>{p.error || '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      </div>
    </>
  )
}
