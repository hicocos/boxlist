import type { WorkerMessage } from "./hash-worker"
import HashWorker from "./hash-worker?worker&inline"

export interface UploadSource {
  file: File
  path: string
}

export const selectedFile = (file: File): UploadSource => ({
  file,
  path: file.webkitRelativePath || file.name,
})

async function collectEntry(
  entry: FileSystemEntry,
  prefix: string,
  files: UploadSource[],
) {
  if (entry.isFile) {
    const fileEntry = entry as FileSystemFileEntry
    const file = await new Promise<File>((resolve, reject) =>
      fileEntry.file(resolve, reject),
    )
    files.push({ file, path: prefix + file.name })
    return
  }
  const reader = (entry as FileSystemDirectoryEntry).createReader()
  const directory = prefix + entry.name + "/"
  for (;;) {
    const entries = await new Promise<FileSystemEntry[]>((resolve, reject) =>
      reader.readEntries(resolve, reject),
    )
    // Browsers may return a directory one batch at a time.
    if (entries.length === 0) return
    for (const child of entries) await collectEntry(child, directory, files)
  }
}

export async function droppedFiles(transfer: DataTransfer): Promise<UploadSource[]> {
  const roots: FileSystemEntry[] = []
  const files: UploadSource[] = []
  // Capture every entry and File while the drop event still grants access.
  for (const item of Array.from(transfer.items ?? [])) {
    if (item.kind !== "file") continue
    const entry = item.webkitGetAsEntry?.()
    if (entry) {
      roots.push(entry)
    } else {
      const file = item.getAsFile()
      if (file) files.push(selectedFile(file))
    }
  }
  if (roots.length === 0 && files.length === 0) {
    return Array.from(transfer.files, selectedFile)
  }
  for (const root of roots) await collectEntry(root, "", files)
  return files
}

export const calculateHash = async (
  file: File,
  onProgress?: (progress: number) => void,
) => {
  return new Promise<{ md5: string; sha1: string; sha256: string }>(
    (resolve, reject) => {
      const worker = new HashWorker()

      const terminate = (fn: () => void) => {
        worker.terminate()
        fn()
      }

      worker.postMessage({ file })

      worker.onmessage = (e: MessageEvent<WorkerMessage>) => {
        const data = e.data
        switch (data.type) {
          case "progress":
            onProgress?.(data.progress)
            break
          case "result":
            terminate(() => resolve(data.hash))
            break
          case "error":
            terminate(() => reject(new Error(data.error)))
            break
        }
      }

      worker.onerror = (e) => terminate(() => reject(e))
    },
  )
}
