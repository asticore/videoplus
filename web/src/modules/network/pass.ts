export type Pass = { videoplus: 'access' | 'link'; server: { body: string; sig: string }; code: string; expiresAt: number }

/** The server's name, for showing which server a file is for. Display only. */
export function serverName(p: Pass): string {
  try {
    const bytes = Uint8Array.from(atob(p.server.body), (c) => c.charCodeAt(0))
    return (JSON.parse(new TextDecoder().decode(bytes)) as { name: string }).name
  } catch { return 'another server' }
}

export async function readPass(input: HTMLInputElement, kind: Pass['videoplus']): Promise<Pass> {
  const file = input.files?.[0]
  if (!file || file.size > 65536) throw new Error('Choose the file you were given.')
  let pass: Pass
  try { pass = JSON.parse(await file.text()) as Pass } catch { throw new Error('That file is not a Video Plus file.') }
  if (pass.videoplus !== kind) throw new Error(kind === 'access' ? 'That is not an access file.' : 'That is not a link file.')
  return pass
}

export function saveFile(name: string, content: unknown) {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([JSON.stringify(content)], { type: 'application/json' }))
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 1000)
}
