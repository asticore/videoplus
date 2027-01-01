export type Rules = {
  autoDownload: boolean; quality: string; audioOnly: boolean; subtitles: string
  chapters: boolean; keepLast: number; deleteWatched: boolean
  onlyWords: string; notWords: string; noShorts: boolean; since: number
}
export type Source = { id: number; kind: string; title: string; kids: boolean; rules: Rules; error: string; new: number }
export type Video = {
  id: number; sourceId: number; source: string; videoId: string; title: string; published: number; short: boolean; new: boolean
  watched: boolean; keep: boolean; status: string; error: string; percent: number; itemId: number
}
export type Settings = { enabled: boolean; folder: string; ytdlp: string; deno: string; problem: string }

export const thumbnail = (v: Video) => `https://i.ytimg.com/vi/${encodeURIComponent(v.videoId)}/mqdefault.jpg`

export function state(v: Video): string {
  switch (v.status) {
    case 'queued': return 'Waiting to download'
    case 'downloading': return `Downloading ${Math.round(v.percent)}%`
    case 'done': return 'Downloaded'
    case 'failed': return 'Download failed'
    case 'trashed': return 'Removed, can be restored'
    default: return ''
  }
}
