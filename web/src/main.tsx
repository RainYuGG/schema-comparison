import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { Alert, Button, ConfigProvider, Empty, Modal, Segmented, Select, Spin } from 'antd'
import zhTW from 'antd/locale/zh_TW'
import { DatabaseOutlined, DownOutlined, ReloadOutlined, ClockCircleOutlined } from '@ant-design/icons'
import { Explorer } from './Explorer'
import { History } from './History'
import { request, type Group } from './model'
import './style.css'

function PeerSelector({
  group,
  peers,
  change,
}: {
  group: Group
  peers: string[]
  change: (p: string[]) => void
}) {
  const [open, setOpen] = useState(false),
    [draft, setDraft] = useState(peers)
  return (
    <>
      <Button
        icon={<DatabaseOutlined />}
        onClick={() => {
          setDraft(peers)
          setOpen(true)
        }}
      >
        {peers.length === group.peers.length ? '全部資料庫' : '已選資料庫'} · {peers.length} 台{' '}
        <DownOutlined />
      </Button>
      <Modal
        title="選擇比對資料庫"
        open={open}
        okText="套用範圍"
        okButtonProps={{ disabled: draft.length < 2 }}
        onCancel={() => setOpen(false)}
        onOk={() => {
          change([...draft].sort())
          setOpen(false)
        }}
      >
        <div className="picker">
          <span>已選 {draft.length} 台，至少選擇 2 台</span>
          <Button type="link" onClick={() => setDraft(group.peers)}>
            全選
          </Button>
          <Button type="link" onClick={() => setDraft([])}>
            清除
          </Button>
        </div>
        <Select
          mode="multiple"
          aria-label="資料庫清單"
          placeholder="輸入或選取資料庫"
          value={draft}
          onChange={setDraft}
          options={group.peers.map((value) => ({ value, label: value }))}
          style={{ width: '100%' }}
        />
      </Modal>
    </>
  )
}
function App() {
  const [view, setView] = useState('結構比對')
  const [groups, setGroups] = useState<Group[]>()
  const [group, setGroup] = useState<Group>()
  const [peers, setPeers] = useState<string[]>([])
  const [revision, bump] = useState(0)
  const [error, setError] = useState(false)
  function select(g: Group) {
    setGroup(g)
    setPeers(g.peers)
  }
  function reload() {
    setGroups(undefined)
    bump((v) => v + 1)
  }
  useEffect(() => {
    const ac = new AbortController()
    setError(false)
    request<Group[]>('groups', ac.signal)
      .then((list) => {
        setGroups(list)
        const current = list.find((g) => g.name === group?.name)
        if (current) {
          const retained = peers.filter((p) => current.peers.includes(p))
          setGroup(current)
          setPeers(
            peers.length === group?.peers.length || retained.length < 2 ? current.peers : retained,
          )
        } else if (list.length) select(list.find((g) => g.ready && g.peers.length >= 2) || list[0])
        else setGroup(undefined)
      })
      .catch(() => {
        if (!ac.signal.aborted) setError(true)
      })
    return () => ac.abort()
  }, [revision])
  const time = group?.time
    ? new Date(group.time).toLocaleString('zh-TW', { timeZone: 'Asia/Taipei', hour12: false })
    : '—'
  return (
    <ConfigProvider
      locale={zhTW}
      theme={{
        token: {
          colorPrimary: '#087768',
          fontFamily: 'Inter, "Noto Sans CJK TC", sans-serif',
          borderRadius: 7,
          controlHeight: 36,
        },
        components: { Tree: { nodeSelectedBg: '#dff4ed', nodeHoverBg: '#f1f6f8', titleHeight: 32 } },
      }}
    >
      <header>
        <div className="bar">
          <div className="brand">
            <svg width="32" height="32" viewBox="0 0 32 32" fill="none">
              <path d="M16 2 30 9 16 16 2 9Z" fill="#62e2bf" />
              <path
                d="m2 15 14 7 14-7M2 21l14 7 14-7"
                stroke="#62e2bf"
                strokeWidth="3.2"
                strokeLinejoin="round"
              />
            </svg>
            Schema Explorer
          </div>
          <span className="stamp">
            <ClockCircleOutlined /> 完整快照　{time}（台北）
          </span>
          <Button type="text" icon={<ReloadOutlined />} onClick={reload}>
            重新整理
          </Button>
        </div>
      </header>
      <div className="shell">
        <div className="top">
          <Segmented
            size="large"
            value={view}
            onChange={setView}
            options={['結構比對', '趨勢與收集狀態']}
          />
          {groups && group && (
            <div className="scope">
              <span>比較群組</span>
              <Select
                aria-label="比較群組"
                value={group.name}
                onChange={(name) => select(groups!.find((g) => g.name === name)!)}
                options={groups?.map((g) => ({ value: g.name, label: g.name }))}
              />
              {view === '結構比對' && group.ready && (
                <PeerSelector key={group.name} group={group} peers={peers} change={setPeers} />
              )}
            </div>
          )}
        </div>
        {error ? (
          <Alert type="error" message="報表讀取失敗，請重新整理。" showIcon />
        ) : !groups ? (
          <Spin />
        ) : !group ? (
          <Empty description="尚未收集任何群組" />
        ) : view === '趨勢與收集狀態' ? (
          <History key={group.name} group={group.name} />
        ) : !group.ready || group.peers.length < 2 ? (
          <Empty
            description={
              group.status === 'FAILED'
                ? '首次完整收集失敗，請檢查收集狀態。'
                : '等待首次完整快照，請執行新版收集器。'
            }
          />
        ) : (
          <>
            {(group.stale || group.status === 'RUNNING') && (
              <Alert
                type="warning"
                showIcon
                message={
                  (group.status === 'FAILED' ? '最近收集失敗' : group.stale ? '快照已過期' : '收集中') +
                  '，目前顯示上次完整結果。'
                }
              />
            )}
            <Explorer
              key={JSON.stringify([group.name, group.run, peers, revision])}
              group={group}
              peers={peers}
              reload={reload}
            />
          </>
        )}
      </div>
    </ConfigProvider>
  )
}
createRoot(document.getElementById('root')!).render(<App />)
