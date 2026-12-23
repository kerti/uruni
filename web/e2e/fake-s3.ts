import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'

// A just-enough S3 on loopback, for the off-site journey (ADR-053): the three
// calls internal/offsite makes (PutObject, GetObject, ListObjectsV2) plus HEAD,
// path-style, one bucket, signatures ignored. The Go client allows plain http to
// a loopback address (internal/offsite/dial.go), so no escape hatch is needed.
// Objects live in memory; `keys()` is what a spec asserts on.

export type FakeS3 = {
  endpoint: string
  keys: () => string[]
  /** From now on a PUT of any key matching `pattern` is refused (403), so a spec can hold the bucket at what it has. */
  refusePuts: (pattern: RegExp) => void
  /** Stores a copy of the object `from` under the key `to`: a dump only the bucket holds. */
  copy: (from: string, to: string) => void
  close: () => Promise<void>
}

const xmlEscape = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')

export async function startFakeS3(bucket: string): Promise<FakeS3> {
  let refused: RegExp | null = null
  const objects = new Map<string, { body: Buffer; modified: Date }>()

  const server: Server = createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', (chunk: Buffer) => chunks.push(chunk))
    req.on('end', () => {
      const url = new URL(req.url ?? '/', 'http://fake')
      const prefix = `/${bucket}`
      if (url.pathname !== prefix && !url.pathname.startsWith(`${prefix}/`)) {
        res.writeHead(404, { 'Content-Type': 'application/xml' }).end('<Error><Code>NoSuchBucket</Code></Error>')
        return
      }
      const key = decodeURIComponent(url.pathname.slice(prefix.length + 1))

      if (key === '' && req.method === 'GET') {
        const want = url.searchParams.get('prefix') ?? ''
        const max = Number(url.searchParams.get('max-keys') ?? '1000')
        const listed = [...objects.entries()]
          .filter(([k]) => k.startsWith(want))
          .sort(([a], [b]) => a.localeCompare(b))
          .slice(0, max)
        const contents = listed
          .map(
            ([k, o]) =>
              `<Contents><Key>${xmlEscape(k)}</Key><Size>${o.body.length}</Size><LastModified>${o.modified.toISOString()}</LastModified></Contents>`,
          )
          .join('')
        res
          .writeHead(200, { 'Content-Type': 'application/xml' })
          .end(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><IsTruncated>false</IsTruncated>${contents}</ListBucketResult>`)
        return
      }

      const found = objects.get(key)
      switch (req.method) {
        case 'PUT':
          if (refused?.test(key)) {
            res.writeHead(403, { 'Content-Type': 'application/xml' }).end('<Error><Code>AccessDenied</Code></Error>')
            return
          }
          objects.set(key, { body: Buffer.concat(chunks), modified: new Date() })
          res.writeHead(200, { ETag: '"fake"' }).end()
          return
        case 'GET':
        case 'HEAD':
          if (!found) {
            res
              .writeHead(404, { 'Content-Type': 'application/xml' })
              .end(req.method === 'HEAD' ? undefined : '<Error><Code>NoSuchKey</Code></Error>')
            return
          }
          res.writeHead(200, { 'Content-Length': found.body.length }).end(req.method === 'HEAD' ? undefined : found.body)
          return
        default:
          res.writeHead(405).end()
      }
    })
  })

  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
  const { port } = server.address() as AddressInfo
  return {
    endpoint: `http://127.0.0.1:${port}`,
    keys: () => [...objects.keys()],
    refusePuts: (pattern) => {
      refused = pattern
    },
    copy: (from, to) => {
      const found = objects.get(from)
      if (!found) throw new Error(`fake S3 has no object ${from}`)
      objects.set(to, { body: Buffer.from(found.body), modified: found.modified })
    },
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  }
}
