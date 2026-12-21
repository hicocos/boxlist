// Stream uncompressed ZIP records. Only the central directory stays in memory.
export interface ZipEntry {
  name: string
  directory: boolean
  size: number
  modified: string
}

const max16 = 0xffff
const max32 = 0xffffffff
const encoder = new TextEncoder()
const crcTable = Uint32Array.from({ length: 256 }, (_, value) => {
  for (let bit = 0; bit < 8; bit++)
    value = value & 1 ? (value >>> 1) ^ 0xedb88320 : value >>> 1
  return value
})

const header = (
  entry: ZipEntry,
  name: Uint8Array,
  record?: { size: number; crc: number; offset: number },
) => {
  // ZIP64 includes only the fields whose classic values would overflow.
  const large = !entry.directory && (record?.size ?? entry.size) >= max32
  const far = record && record.offset >= max32
  const extra = large || far ? 4 + (large ? 16 : 0) + (far ? 8 : 0) : 0
  const start = record ? 46 : 30
  const bytes = new Uint8Array(start + name.length + extra)
  const view = new DataView(bytes.buffer)
  const version = extra ? 45 : 20
  view.setUint32(0, record ? 0x02014b50 : 0x04034b50, true)
  if (record) {
    view.setUint16(4, version, true)
    if (entry.directory) view.setUint32(38, 0x10, true)
    view.setUint32(42, Math.min(record.offset, max32), true)
  }
  const base = record ? 6 : 4
  view.setUint16(base, version, true)
  // UTF-8 names, with a trailing data descriptor for streamed files.
  view.setUint16(base + 2, entry.directory ? 0x0800 : 0x0808, true)
  const date = new Date(entry.modified)
  if (date.getFullYear() >= 1980 && date.getFullYear() <= 2107) {
    view.setUint16(
      base + 6,
      (date.getHours() << 11) |
        (date.getMinutes() << 5) |
        (date.getSeconds() >> 1),
      true,
    )
    view.setUint16(
      base + 8,
      ((date.getFullYear() - 1980) << 9) |
        ((date.getMonth() + 1) << 5) |
        date.getDate(),
      true,
    )
  } else {
    view.setUint16(base + 8, 33, true) // 1980-01-01
  }
  view.setUint32(base + 10, record?.crc ?? 0, true)
  const size = large ? max32 : (record?.size ?? 0)
  view.setUint32(base + 14, size, true)
  view.setUint32(base + 18, size, true)
  view.setUint16(base + 22, name.length, true)
  view.setUint16(base + 24, extra, true)
  bytes.set(name, start)
  if (extra) {
    const i = start + name.length
    view.setUint16(i, 1, true)
    view.setUint16(i + 2, extra - 4, true)
    if (large) {
      const length = BigInt(record?.size ?? entry.size)
      view.setBigUint64(i + 4, length, true)
      view.setBigUint64(i + 12, length, true)
    }
    if (far) view.setBigUint64(bytes.length - 8, BigInt(record.offset), true)
  }
  return bytes
}

const descriptor = (size: number, crc: number) => {
  const bytes = new Uint8Array(size >= max32 ? 24 : 16)
  const view = new DataView(bytes.buffer)
  view.setUint32(0, 0x08074b50, true)
  view.setUint32(4, crc, true)
  if (size >= max32) {
    view.setBigUint64(8, BigInt(size), true)
    view.setBigUint64(16, BigInt(size), true)
  } else {
    view.setUint32(8, size, true)
    view.setUint32(12, size, true)
  }
  return bytes
}

const endRecord = (count: number, size: number, offset: number) => {
  const zip64 = count >= max16 || size >= max32 || offset >= max32
  const base = zip64 ? 76 : 0
  const bytes = new Uint8Array(base + 22)
  const view = new DataView(bytes.buffer)
  if (zip64) {
    view.setUint32(0, 0x06064b50, true)
    view.setBigUint64(4, 44n, true)
    view.setUint16(12, 45, true)
    view.setUint16(14, 45, true)
    view.setBigUint64(24, BigInt(count), true)
    view.setBigUint64(32, BigInt(count), true)
    view.setBigUint64(40, BigInt(size), true)
    view.setBigUint64(48, BigInt(offset), true)
    // Locator for the ZIP64 end record.
    view.setUint32(56, 0x07064b50, true)
    view.setBigUint64(64, BigInt(offset + size), true)
    view.setUint32(72, 1, true)
  }
  view.setUint32(base, 0x06054b50, true)
  view.setUint16(base + 8, Math.min(count, max16), true)
  view.setUint16(base + 10, Math.min(count, max16), true)
  view.setUint32(base + 12, Math.min(size, max32), true)
  view.setUint32(base + 16, Math.min(offset, max32), true)
  return bytes
}

export async function writeZip<T extends ZipEntry>(
  entries: readonly T[],
  output: WritableStream<Uint8Array>,
  open: (entry: T) => Promise<ReadableStream<Uint8Array>>,
  signal: AbortSignal,
  onBytes?: (length: number) => void,
) {
  const writer = output.getWriter()
  const directory: Uint8Array[] = []
  let offset = 0
  const write = async (data: Uint8Array) => {
    signal.throwIfAborted()
    await writer.write(data)
    offset += data.length
  }
  try {
    for (const entry of entries) {
      signal.throwIfAborted()
      const name = encoder.encode(entry.name + (entry.directory ? "/" : ""))
      if (name.length > max16)
        throw new Error(`ZIP path too long: ${entry.name}`)
      const start = offset
      let size = 0
      let crc = -1
      await write(header(entry, name))
      if (!entry.directory) {
        const input = await open(entry)
        await input.pipeTo(
          new WritableStream({
            write(chunk) {
              for (let i = 0; i < chunk.length; i++)
                crc = (crc >>> 8) ^ crcTable[(crc ^ chunk[i]) & 0xff]
              size += chunk.length
              onBytes?.(chunk.length)
              return write(chunk)
            },
          }),
          { signal },
        )
        if (entry.size > 0 && size !== entry.size)
          throw new Error(`${entry.name} (${size} / ${entry.size} B)`)
        await write(descriptor(size, ~crc))
      }
      directory.push(header(entry, name, { size, crc: ~crc, offset: start }))
    }
    const start = offset
    for (const record of directory) await write(record)
    await write(endRecord(directory.length, offset - start, start))
    await writer.close()
  } catch (error) {
    await writer.abort(error)
    throw error
  } finally {
    writer.releaseLock()
  }
}
