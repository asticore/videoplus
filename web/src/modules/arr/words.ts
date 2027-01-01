const events: Record<string, string> = {
  grabbed: 'Sent to the download program', imported: 'Added to the library', matched: 'Matched again', failed: 'Failed', deleted: 'Deleted', renamed: 'Renamed', ignored: 'Taken out of the queue', removed: 'Taken out of the queue',
}
export const eventName = (e: string) => events[e] ?? e

const states: Record<string, string> = {
  queued: 'Waiting to start', downloading: 'Downloading', paused: 'Paused', stalled: 'Stuck', completed: 'Downloaded', importing: 'Adding to the library',
  imported: 'In the library, still sharing', attention: 'Needs you', failed: 'Failed', warning: 'Has a problem',
}
export const stateName = (s: string) => states[s] ?? s

export const noticeNames: Record<string, string> = {
  grabbed: 'A download starts', imported: 'Something new is ready', failed: 'A download fails', attention: 'A download needs you', health: 'Something stops working',
  requested: 'Someone asks for a title', answered: 'A request is answered', deleted: 'Something is deleted',
}
