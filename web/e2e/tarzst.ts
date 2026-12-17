import { createHash } from 'node:crypto'
import { zstdCompressSync } from 'node:zlib'

/**
 * tarZst packs files into a tar stream compressed with zstd, as the runner
 * archives /memory and /storage (internal/runner/state.go): regular files
 * only, ustar headers, directories implied by the paths.
 */
export function tarZst(files: Record<string, string | Uint8Array>): Buffer {
  const blocks: Buffer[] = []
  for (const [name, content] of Object.entries(files)) {
    const body = Buffer.from(content)
    blocks.push(header(name, body.length), body, Buffer.alloc((512 - (body.length % 512)) % 512))
  }
  blocks.push(Buffer.alloc(1024))
  return zstdCompressSync(Buffer.concat(blocks))
}

export const sha256 = (b: Buffer) => createHash('sha256').update(b).digest('hex')

function header(name: string, size: number): Buffer {
  if (Buffer.byteLength(name) > 100) throw new Error(`${name}: names over 100 bytes need a prefix, which tarZst does not write`)
  const h = Buffer.alloc(512)
  const put = (s: string, at: number, len: number) => h.write(s, at, len, 'ascii')
  const octal = (n: number, len: number) => n.toString(8).padStart(len - 1, '0') + '\0'
  h.write(name, 0, 100, 'utf8')
  put(octal(0o644, 8), 100, 8)
  put(octal(10001, 8), 108, 8)
  put(octal(10001, 8), 116, 8)
  put(octal(size, 12), 124, 12)
  put(octal(Math.floor(Date.now() / 1000), 12), 136, 12)
  put('        ', 148, 8) // the checksum counts its own field as spaces
  put('0', 156, 1) // a regular file
  put('ustar\0', 257, 6)
  put('00', 263, 2)
  const sum = h.reduce((a, b) => a + b, 0)
  put(sum.toString(8).padStart(6, '0') + '\0 ', 148, 8)
  return h
}
