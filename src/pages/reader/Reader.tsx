import axios from "axios"
import {
  batch,
  createEffect,
  createMemo,
  createSignal,
  lazy,
  on,
  onCleanup,
  Show,
  Suspense,
} from "solid-js"
import { useRouter, useT, useTitle } from "~/hooks"
import { getLinkByDirAndObj } from "~/hooks/useLink"
import { getSetting, me, password } from "~/store"
import { Obj } from "~/types"
import { fsList, joinBase } from "~/utils"
import { clearHistory, getDirectoryReturnHref, getHistoryScope, getReaderDirectorySnapshot } from "~/store/history"
import { isPlainReaderClick, readerCommand } from "./reader-command"
import {
  isReaderImage,
  readProgress,
  writeProgress,
  validDirectory,
  ReaderImage,
} from "./reader-utils"
import { createDerivativeMedia, readerQuality, readyDerivative, type ReaderQuality } from "~/utils/derivative-policy"
import { createDerivativeStatusBatch, probeDerivative } from "~/utils/derivatives"
import SingleReader from "./SingleReader"
import ReaderTools from "./ReaderTools"
import "./reader-workspace.css"
import "./reader.css"

const ContinuousReader = lazy(() => import("./ContinuousReader"))

export default function Reader() {
  const { searchParams, setSearchParams, to } = useRouter()
  const directory = createMemo(() =>
    typeof searchParams.dir === "string" ? searchParams.dir : "/",
  )
  const t = useT()
  const directoryName = createMemo(() =>
    directory().split("/").filter(Boolean).pop() || t("manage.sidemenu.home"),
  )
  useTitle(() => `${directoryName()} · ${t("reader.title")} | ${getSetting("site_title")}`)
  const [quality, setQuality] = createSignal<ReaderQuality>((() => {
    try { return readerQuality(localStorage.getItem("openlist-reader-quality")) } catch { return "preview" }
  })())
  const changeQuality = (value: ReaderQuality) => {
    setQuality(value)
    try { localStorage.setItem("openlist-reader-quality", value) } catch { /* optional preference */ }
  }
  const statusBatch = createMemo(() => {
    getHistoryScope()
    const scope = createDerivativeStatusBatch(directory(), password())
    onCleanup(() => scope.dispose())
    return scope
  })
  const [files, setFiles] = createSignal<Obj[]>([])
  const [loading, setLoading] = createSignal(true)
  const [loadedEntries, setLoadedEntries] = createSignal(0)
  const [totalEntries, setTotalEntries] = createSignal(0)
  const [error, setError] = createSignal("")
  const [reload, setReload] = createSignal(0)
  const [mode, setMode] = createSignal<"continuous" | "single">("continuous")

  const [index, setIndex] = createSignal(0)
  const [fraction, setFraction] = createSignal(0)
  const [command, setCommand] = createSignal(readerCommand(0))
  const [immersive, setImmersive] = createSignal(false)
  const [width, setWidth] = createSignal((() => {
    try {
      const saved = localStorage.getItem("openlist-reader-width")
      return saved === "wide" || saved === "full" || saved === "comfortable" ? saved : "comfortable"
    } catch { return "comfortable" }
  })())
  const [gap, setGap] = createSignal((() => {
    try {
      return localStorage.getItem("openlist-reader-gap") === "4" ? 4 : 0
    } catch { return 0 }
  })())
  const changeWidth = (value: string) => {
    setWidth(value)
    try { localStorage.setItem("openlist-reader-width", value) } catch { /* optional */ }
  }
  const changeGap = (value: number) => {
    setGap(value)
    try { localStorage.setItem("openlist-reader-gap", String(value)) } catch { /* optional */ }
  }
  const [dismissMissingPreview, setDismissMissingPreview] = createSignal(false)
  const [notice, setNotice] = createSignal("")
  const [fullscreen, setFullscreen] = createSignal(false)
  const collator = new Intl.Collator("zh-CN", {
    numeric: true,
    sensitivity: "base",
  })
  const key = () => `${me().id}:${me().base_path}:${directory()}`
  const sorted = createMemo(() =>
    [...files()].sort(
      (a, b) =>
        collator.compare(a.name, b.name) || a.name.localeCompare(b.name),
    ),
  )
  const items = createMemo<ReaderImage[]>(() =>
    sorted().map((o) => {
      const original = getLinkByDirAndObj(directory(), o, "direct", false, true)
      const scope = statusBatch()
      return {
        key: o.name,
        name: o.name,
        size: o.size,
        src: original,
        original,
        thumb: o.thumb,
        derivatives: o.derivatives,
        media: createDerivativeMedia({ profile: "reader", probe: probeDerivative, derivatives: o.derivatives,
          original, originalBytes: o.size, refresh: signal => scope.refresh(o.name, signal) }),
      }
    }),
  )
  let ready = false
  let loadedProgressKey = ""
  let saveTimer: ReturnType<typeof setTimeout> | undefined
  const save = () => {
    if (!ready || !items()[index()]) return
    writeProgress(loadedProgressKey, {
      name: items()[index()].name,
      fraction: fraction(),
      mode: mode(),
      reverse: false,
      gap: 0,
      time: Date.now(),
    })
  }
  const saveSoon = () => {
    clearTimeout(saveTimer)
    saveTimer = setTimeout(() => {
      save()
      const current = items()[index()]
      if (
        ready &&
        current &&
        (searchParams.file !== current.name || searchParams.mode !== mode())
      )
        setSearchParams({ file: current.name, mode: mode() }, { replace: true })
    }, 500)
  }
  const progress = (next: number, part: number) => {
    if (!ready || next < 0 || next >= items().length) return
    batch(() => {
      setIndex(next)
      setFraction(Math.max(0, Math.min(1, part)))
    })
    saveSoon()
  }
  const jump = (next: number, part = 0) => {
    if (!items().length) return
    next = Math.max(0, Math.min(items().length - 1, next))
    batch(() => {
      setCommand(readerCommand(next, part))
      progress(next, part)
    })
    setSearchParams(
      { file: items()[next].name, mode: mode() },
      { replace: true },
    )
  }
  const changeMode = (value: "continuous" | "single") => {
    batch(() => {
      setCommand(readerCommand(index(), fraction()))
      setMode(value)
    })
    setSearchParams(
      { mode: value, file: items()[index()]?.name },
      { replace: true },
    )
    saveSoon()
  }

  createEffect(
    on([directory, reload, getHistoryScope, password], async () => {
      save()
      ready = false
      const dir = directory()
      const cancel = axios.CancelToken.source()
      let stopped = false
      onCleanup(() => {
        stopped = true
        cancel.cancel()
      })
      batch(() => {
        setLoading(true)
        setError("")
        setFiles([])
        setLoadedEntries(0)
        setTotalEntries(0)
        setNotice("")
      })
      if (!validDirectory(dir)) {
        setError(t("reader.invalid_folder"))
        setLoading(false)
        return
      }
      const resume = readProgress(key())
      const explicitFile =
        typeof searchParams.file === "string" ? searchParams.file : ""
      const initialMode =
        searchParams.mode === "single"
          ? "single"
          : searchParams.mode === "continuous"
            ? "continuous"
            : resume?.mode || "continuous"
      // Old order/gap preferences are intentionally retired; keep only position.
      setMode(initialMode)
      const collected = new Map<string, Obj>()
      const seen = new Set<string>()
      const cached = reload() === 0 ? getReaderDirectorySnapshot(dir) : undefined
      let count = cached?.length ?? 0
      if (cached) {
        for (const obj of cached) {
          if (isReaderImage(obj)) collected.set(obj.name, obj)
        }
        setLoadedEntries(count)
        setTotalEntries(count)
      }
      try {
        for (let page = 1; !cached; page++) {
          const timeout = setTimeout(
            () => cancel.cancel(t("reader.folder_timeout")),
            30000,
          )
          const response = await fsList(
            dir,
            password(),
            page,
            200,
            false,
            cancel.token,
          ).finally(() => clearTimeout(timeout))
          if (stopped) return
          if (response.code !== 200) {
            clearHistory(dir)
            throw new Error(response.message || t("reader.folder_failed"))
          }
          const content = response.data.content || []
          const total = response.data.total
          if (!Number.isFinite(total) || total < 0)
            throw new Error(t("reader.invalid_total"))
          let added = 0
          for (const obj of content) {
            if (seen.has(obj.name)) continue
            seen.add(obj.name)
            added++
            if (isReaderImage(obj)) collected.set(obj.name, obj)
          }
          count += added
          setLoadedEntries(count)
          setTotalEntries(total)
          if (count > 100000) throw new Error(t("reader.too_large"))
          if (count >= total) break
          if (!added || !content.length)
            throw new Error(t("reader.incomplete"))
          if (page >= 500 || count >= 100000)
            throw new Error(t("reader.entry_limit"))
        }
        if (stopped) return
        setFiles([...collected.values()])
        let next = Math.max(
          0,
          items().findIndex((o) => o.name === (explicitFile || resume?.name)),
        )
        let part =
          resume && resume.name === items()[next]?.name ? resume.fraction : 0
        batch(() => {
          setIndex(next)
          setFraction(part)
          setCommand(readerCommand(next, part))
        })

        loadedProgressKey = key()
        ready = true
        setLoading(false)
      } catch (e) {
        if (stopped) return
        setError(e instanceof Error ? e.message : t("reader.folder_failed"))
        setLoading(false)
      }
    }),
  )
  const fullChange = () => setFullscreen(!!document.fullscreenElement)
  document.addEventListener("fullscreenchange", fullChange)
  window.addEventListener("pagehide", save)
  const hidden = () => {
    if (document.hidden) save()
  }
  document.addEventListener("visibilitychange", hidden)
  onCleanup(() => {
    save()
    clearTimeout(saveTimer)
    document.removeEventListener("fullscreenchange", fullChange)
    document.removeEventListener("visibilitychange", hidden)
    window.removeEventListener("pagehide", save)
  })
  const toggleFullscreen = async () => {
    try {
      if (document.fullscreenElement) await document.exitFullscreen()
      else await document.documentElement.requestFullscreen()
    } catch {
      setNotice(t("reader.fullscreen_unavailable"))
    }
  }
  const returnUrl = () =>
    joinBase(
      getDirectoryReturnHref(validDirectory(directory()) ? directory() : "/"),
    )
  const returnToDirectory = (event: MouseEvent) => {
    save()
    if (!isPlainReaderClick(event)) return
    event.preventDefault()
    // A cold Home chunk may suspend navigation. Stop the pending progress URL
    // write now, otherwise it navigates back to /@reader before cleanup runs.
    clearTimeout(saveTimer)
    ready = false
    to(returnUrl(), true, { preserveHistory: true, scroll: false })
  }
  return (
    <main
      class="directory-reader"
      classList={{ "is-immersive": immersive() }}
      data-width={width()}
    >
      <div class="reader-chrome">
        <header class="reader-header">
          <a
            class="reader-return"
            href={returnUrl()}
            data-restore-history
            onClick={returnToDirectory}
          >
            ‹ {t("reader.back")}
          </a>
          <strong class="reader-title" title={directory()}>
            {directoryName()}
          </strong>
          <button
            type="button"
            onClick={toggleFullscreen}
          >
            {fullscreen() ? t("reader.exit_fullscreen") : t("reader.fullscreen")}
          </button>
          <a
            href={returnUrl()}
            data-restore-history
            onClick={returnToDirectory}
            aria-label={t("reader.close_reader")}
            class="reader-close"
          >
            ×
          </a>
        </header>
      </div>
      <Show when={!loading() && !error() && items().length > 0}>
        <ReaderTools
          items={items()}
          index={index()}
          mode={mode()}
          immersive={immersive()}
          width={width()}
          gap={gap()}
          onJump={jump}
          onMode={changeMode}
          onImmersive={setImmersive}
          onWidth={changeWidth}
          onGap={changeGap}
          onFullscreen={toggleFullscreen}
          quality={quality()}
          onQuality={changeQuality}
          refreshThumbnail={(name, signal) => statusBatch().refresh(name, signal)}
        />
      </Show>
      <Show when={!dismissMissingPreview() && quality() === "preview" && !loading() && items()[index()] && !readyDerivative(items()[index()].derivatives?.reader)}>
        <p class="reader-notice" role="status">
          <span>{t("derivatives.missing_preview")}</span>
          <button
            type="button"
            aria-label={t("reader.dismiss_notice")}
            onClick={() => setDismissMissingPreview(true)}
          >
            ×
          </button>
        </p>
      </Show>
      <Show when={notice()}>
        <p class="reader-notice" role="status">
          {notice()}
          <button
            type="button"
            aria-label={t("reader.dismiss_notice")}
            onClick={() => setNotice("")}
          >
            ×
          </button>
        </p>
      </Show>
      <Show when={loading()}>
        <p class="reader-message" role="status">
          {t("reader.reading_folder", {
            loaded: loadedEntries(),
            total: totalEntries() || "…",
          })}
        </p>
      </Show>
      <Show when={error()}>
        <div class="reader-message" role="alert">
          <p>{error()}</p>
          <p>{t("reader.unlock")}</p>
          <button type="button" onClick={() => setReload(reload() + 1)}>
            {t("reader.retry")}
          </button>
          <a
            href={returnUrl()}
            data-restore-history
            onClick={returnToDirectory}
          >
            {t("reader.back")}
          </a>
        </div>
      </Show>
      <Show when={!loading() && !error()}>
        <Show
          when={items().length > 0}
          fallback={
            <p class="reader-message">
              {t("reader.no_supported_images")}
            </p>
          }
        >
          <Show
            when={mode() === "continuous"}
            fallback={
              <SingleReader
                items={items()}
                index={index()}
                quality={quality()}
                onChange={(i) => jump(i)}
              />
            }
          >
            <Suspense
              fallback={<p class="reader-message">{t("reader.opening_continuous")}</p>}
            >
              <ContinuousReader
                items={items()}
                command={command()}
                quality={quality()}
                gap={gap()}
                onProgress={progress}
                onOpen={(i: number) => {
                  jump(i)
                  changeMode("single")
                }}
              />
            </Suspense>
          </Show>
        </Show>
      </Show>
    </main>
  )
}
