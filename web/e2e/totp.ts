import { createHmac } from 'node:crypto'

/** totp is the code an authenticator app shows for a base32 secret (RFC 6238, SHA-1, 30 s, 6 digits). */
export function totp(secret: string, at = Date.now()): string {
  let bits = ''
  for (const c of secret) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')
  const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((b) => parseInt(b, 2)))
  const counter = Buffer.alloc(8)
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 30_000)))
  const mac = createHmac('sha1', key).update(counter).digest()
  const n = mac.readUInt32BE(mac[19]! & 15) & 0x7fffffff
  return String(n % 1_000_000).padStart(6, '0')
}
