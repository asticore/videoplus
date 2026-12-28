import { api } from '../../lib/api'

type Challenge = { challenge: string; rpId: string; userId?: string; userName?: string; exclude?: string[] }

const bytes = (s: string) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0))
const text = (b: ArrayBuffer) => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')

/** Passkeys need https, or localhost. */
export const hasPasskeys = () => window.isSecureContext && !!window.PublicKeyCredential

export async function addPasskey(name: string) {
  const c = await api<Challenge>('POST', '/api/signin/passkeys/new')
  const made = (await navigator.credentials.create({
    publicKey: {
      challenge: bytes(c.challenge),
      rp: { id: c.rpId, name: 'Video Plus' },
      user: { id: bytes(c.userId!), name: c.userName!, displayName: c.userName! },
      pubKeyCredParams: [{ type: 'public-key', alg: -7 }, { type: 'public-key', alg: -257 }],
      authenticatorSelection: { residentKey: 'required', userVerification: 'required' },
      excludeCredentials: (c.exclude ?? []).map((id) => ({ type: 'public-key' as const, id: bytes(id) })),
    },
  })) as PublicKeyCredential
  const res = made.response as AuthenticatorAttestationResponse
  await api('POST', '/api/signin/passkeys', {
    name, id: text(made.rawId), clientDataJSON: text(res.clientDataJSON),
    authenticatorData: text(res.getAuthenticatorData()), publicKey: text(res.getPublicKey()!),
  })
}

export async function signInWithPasskey() {
  const c = await api<Challenge>('POST', '/api/signin/passkeys/challenge')
  const got = (await navigator.credentials.get({
    publicKey: { challenge: bytes(c.challenge), rpId: c.rpId, userVerification: 'required' },
  })) as PublicKeyCredential
  const res = got.response as AuthenticatorAssertionResponse
  await api('POST', '/api/signin/passkeys/login', {
    id: text(got.rawId), clientDataJSON: text(res.clientDataJSON),
    authenticatorData: text(res.authenticatorData), signature: text(res.signature),
  })
}
