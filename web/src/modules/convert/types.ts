export type Options = {
  codec: string; container: string; quality: string; maxHeight: number; maxGBPerHour: number; hdr: string
  audio: string; maxChannels: number; audioLanguages: string[]; subtitles: string; subtitleLanguages: string[]
  minSaving: number; anySize: boolean
}
export type Condition = { field: string; op: string; value: string }
export type Step = { when: Condition[]; do: string; value: string }
export type Rule = Options & { preset: string; auto: boolean; keepBoth: boolean; autoReplace: boolean; steps: Step[]; tdarrLibrary: string }
export type Preset = { id: string; name: string; description: string; options: Options }
export type Library = {
  id: number; name: string; kind: string; files: number; size: number; saved: boolean; rule: Rule
  audioLanguages: string[]; subtitleLanguages: string[]
}
export type Preview = {
  total: number; convert: number; sizeNow: number; estimate: number; tdarr: number
  skipped: { reason: string; count: number }[]
  files: { name: string; size: number; estimate: number; what: string[]; warnings: string[] }[]
}
export type Settings = {
  paused: boolean; hours: boolean; from: string; to: string; streaming: string; stopNow: boolean; checkNew: string
}
export type Worker = {
  id: number; name: string; online: boolean; busy: number; waiting: string; found: string
  limit: number; hardware: string; threads: number; fast: boolean
}
export type Task = {
  id: number; kind: string; status: string; name: string; library: string; worker: string; progress: number; note: string
  sizeBefore: number; sizeAfter: number; score: number | null; canUndo: boolean; keepBoth: boolean; finishedAt: number | null
}
export type Overview = {
  saved: number; held: number; heldFiles: number; converted: number; queued: number; checks: number; damaged: number
  running: Task[]; workers: Worker[]; settings: Settings
  libraries: { id: number; name: string; converted: number; before: number; after: number }[]
}
export type Tdarr = {
  url: string; hasKey: boolean; pathFrom: string; pathTo: string; connected: boolean; problem: string
  queue: number; done: number; failed: number; savedGB: number; libraries: { id: string; name: string }[]
}

export const files = (n: number) => `${n.toLocaleString()} ${n === 1 ? 'file' : 'files'}`
