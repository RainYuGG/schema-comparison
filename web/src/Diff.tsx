import { useEffect, useRef } from 'react'
import * as monaco from 'monaco-editor/esm/vs/editor/editor.api'
import EditorWorker from 'monaco-editor/esm/vs/editor/editor.worker?worker'

self.MonacoEnvironment = { getWorker: () => new EditorWorker() }

export default function Diff({ left, right }: { left: string; right: string }) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const original = monaco.editor.createModel(left, 'plaintext')
    const modified = monaco.editor.createModel(right, 'plaintext')
    const editor = monaco.editor.createDiffEditor(ref.current!, {
      readOnly: true,
      originalEditable: false,
      renderSideBySide: true,
      useInlineViewWhenSpaceIsLimited: false,
      automaticLayout: true,
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      wordWrap: 'on',
      ignoreTrimWhitespace: false,
      renderOverviewRuler: false,
      fontSize: 13,
    })
    editor.setModel({ original, modified })
    return () => {
      editor.dispose()
      original.dispose()
      modified.dispose()
    }
  }, [left, right])
  return <div className="diff" ref={ref} />
}
