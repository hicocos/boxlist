import axios from "axios"
import streamSaver from "streamsaver"
import { createSignal, onCleanup, onMount, Show } from "solid-js"
import {
  Button,
  ModalBody,
  ModalFooter,
  Progress,
  ProgressIndicator,
  Text,
  VStack,
} from "@hope-ui/solid"
import { collectDownloads, useRouter, useT } from "~/hooks"
import { getFileSize, joinBase, pathBase } from "~/utils"
import { writeZip } from "~/utils/zip-stream"
import type { Obj } from "~/types"

streamSaver.mitm = joinBase("streamer", "mitm.html")

const PackageDownload = (props: { selection: Obj[]; onClose: () => void }) => {
  const t = useT()
  const { pathname, isShare } = useRouter()
  const [status, setStatus] = createSignal("fetching_struct")
  const [detail, setDetail] = createSignal("")
  const [bytes, setBytes] = createSignal(0)
  const [total, setTotal] = createSignal(0)
  const [current, setCurrent] = createSignal(0)
  const [count, setCount] = createSignal(0)
  const running = () => ["fetching_struct", "downloading"].includes(status())
  const scan = axios.CancelToken.source()
  const controller = new AbortController()
  const { signal } = controller
  const cancel = () => {
    scan.cancel()
    controller.abort()
  }
  onCleanup(cancel)

  onMount(async () => {
    const selected = props.selection
    const single = selected.length === 1
    const dir = pathname()
    const saveName =
      (single ? selected[0].name : pathBase(dir)) || t("manage.sidemenu.home")
    try {
      const entries = await collectDownloads(
        selected,
        dir,
        isShare(),
        scan.token,
        setDetail,
      )
      signal.throwIfAborted()
      // A single folder already names the archive. Keep its entry if empty.
      if (single && selected[0].is_dir && entries.length > 1) {
        entries.shift()
        for (const entry of entries)
          entry.name = entry.name.slice(saveName.length + 1)
      }
      const files = entries.filter((entry) => !entry.directory)
      setCount(files.length)
      setTotal(files.reduce((sum, entry) => sum + Math.max(0, entry.size), 0))
      setStatus("downloading")
      let written = 0
      let lastUpdate = 0
      await writeZip(
        entries,
        streamSaver.createWriteStream(`${saveName}.zip`),
        async (entry) => {
          setCurrent((n) => n + 1)
          setDetail(entry.name)
          const res = await fetch(entry.url, { signal })
          if (!res.ok || !res.body) {
            await res.body?.cancel()
            throw new Error(`${entry.name} · ${res.status} ${res.statusText}`)
          }
          return res.body
        },
        signal,
        (length) => {
          written += length
          const now = performance.now()
          if (now - lastUpdate > 150) {
            setBytes(written)
            lastUpdate = now
          }
        },
      )
      setDetail(`${saveName}.zip`)
      setStatus("success")
    } catch (error) {
      if (signal.aborted) return
      setStatus(
        status() === "fetching_struct" ? "fetching_struct_failed" : "failed",
      )
      setDetail(error instanceof Error ? error.message : String(error))
    }
  })
  return (
    <>
      <ModalBody>
        <VStack w="$full" alignItems="stretch" spacing="$2">
          <Text role="status" fontWeight="$semibold">
            {t("home.package_download." + status())}
          </Text>
          <Show when={status() === "downloading" && count() > 0}>
            <Show when={total() > 0}>
              <Progress
                aria-label={t("tasks.attr.progress")}
                rounded="$full"
                size="sm"
                value={Math.min(100, (bytes() / total()) * 100)}
              >
                <ProgressIndicator color="$info8" />
              </Progress>
            </Show>
            <Text size="sm">
              {current()} / {count()} · {bytes() ? getFileSize(bytes()) : "0B"}
              {total() > 0 ? " / " + getFileSize(total()) : ""}
            </Text>
          </Show>
          <Text
            size="sm"
            maxH="30vh"
            overflowY="auto"
            css={{ overflowWrap: "anywhere" }}
          >
            {detail()}
          </Text>
        </VStack>
      </ModalBody>
      <ModalFooter>
        <Button
          colorScheme={running() ? "neutral" : "info"}
          onClick={() => {
            if (running()) cancel()
            props.onClose()
          }}
        >
          {t(running() ? "global.cancel" : "global.close")}
        </Button>
      </ModalFooter>
    </>
  )
}

export default PackageDownload
