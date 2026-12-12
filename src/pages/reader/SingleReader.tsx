import {
  batch,
  createEffect,
  createSignal,
  on,
  onCleanup,
  Show,
} from "solid-js"
import type { ReaderImage } from "./reader-utils"
import type { ReaderQuality } from "~/utils/derivative-policy"
import { readerImageTimeout } from "./reader-loading-policy"
import { useT } from "~/hooks"

export default function SingleReader(props: {
  items: ReaderImage[]
  index: number
  quality?: ReaderQuality
  onChange: (index: number) => void
}) {
  const t = useT()
  const [zoom, setZoom] = createSignal(false)
  const [playing, setPlaying] = createSignal(false)
  const [state, setState] = createSignal("loading")
  const [retry, setRetry] = createSignal(0)
  const [elapsed, setElapsed] = createSignal(0)
  const [ended, setEnded] = createSignal(false)
  const slideDuration = 4000
  let savedPosition: { key: string; x: number; y: number } | undefined
  let stage!: HTMLDivElement
  let timer: ReturnType<typeof setInterval> | undefined
  let pointer: { x: number; y: number; id: number } | undefined
  const move = (delta: number) => {
    const next = props.index + delta
    if (next >= 0 && next < props.items.length) props.onChange(next)
    else setPlaying(false)
  }
  createEffect(() => {
    props.items[props.index]?.key
    setZoom(false)
    stage?.scrollTo(0, 0)
  })
  createEffect(
    on([playing, state, () => props.items[props.index]?.key], () => {
      clearInterval(timer)
      if (!playing() || state() !== "ready") return
      // A single clock drives both feedback and slide advance; loading is excluded.
      const started = performance.now() - elapsed()
      timer = setInterval(() => {
        if (document.hidden) {
          setPlaying(false)
          return
        }
        const value = Math.min(slideDuration, performance.now() - started)
        batch(() => {
          setElapsed(value)
          if (value >= slideDuration) {
            clearInterval(timer)
            if (props.index >= props.items.length - 1) {
              setEnded(true)
              setPlaying(false)
            } else move(1)
          }
        })
      }, 50)
    }),
  )
  const visibility = () => {
    if (document.hidden) setPlaying(false)
  }
  document.addEventListener("visibilitychange", visibility)
  onCleanup(() => {
    clearInterval(timer)
    document.removeEventListener("visibilitychange", visibility)
  })
  return (
    <section class="reader-single" aria-label={t("reader.single_view")}>
      <div class="reader-single-tools">
        <button
          type="button"
          aria-label={t("reader.previous")}
          disabled={props.index === 0}
          onClick={() => move(-1)}
        >
          ‹
        </button>
        <button
          type="button"
          aria-pressed={zoom()}
          onClick={() => setZoom(!zoom())}
        >
          {zoom() ? t("reader.fit") : t("derivatives.zoom")}
        </button>
        <button
          type="button"
          aria-pressed={playing()}
          disabled={props.items.length <= 1}
          onClick={() => {
            if (playing()) {
              setPlaying(false)
              return
            }
            if (props.items.length <= 1) return
            batch(() => {
              if (ended() || props.index >= props.items.length - 1) {
                setEnded(false)
                setElapsed(0)
                props.onChange(0)
              }
              setPlaying(true)
            })
          }}
        >
          {props.items.length <= 1
            ? t("reader.one_image")
            : playing()
              ? t("reader.pause")
              : ended() || props.index >= props.items.length - 1
                ? t("reader.restart")
                : t("reader.play")}
        </button>
        <button
          type="button"
          aria-label={t("reader.next")}
          disabled={props.index >= props.items.length - 1}
          onClick={() => move(1)}
        >
          ›
        </button>
      </div>
      <Show when={playing()}>
        <div class="reader-playback" aria-label={t("reader.playback_progress")}>
          <span class="reader-playback-label">
            {state() === "ready"
              ? t(
                  props.index === props.items.length - 1
                    ? "reader.ends_in"
                    : "reader.next_in",
                  { seconds: (Math.ceil((slideDuration - elapsed()) / 100) / 10).toFixed(1) },
                )
              : t("reader.loading_next")}
          </span>
          <div
            class="reader-playback-track"
            role="progressbar"
            aria-label={t("reader.slide_progress")}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.round((elapsed() / slideDuration) * 100)}
          >
            <div
              class="reader-playback-fill"
              style={{ transform: `scaleX(${elapsed() / slideDuration})` }}
            />
          </div>
        </div>
      </Show>
      <div
        class="reader-single-stage"
        classList={{ "is-zoomed": zoom() }}
        ref={stage}
        onPointerDown={(e) => {
          if (!e.isPrimary || zoom()) {
            pointer = undefined
            return
          }
          pointer = { x: e.clientX, y: e.clientY, id: e.pointerId }
        }}
        onPointerCancel={() => {
          pointer = undefined
        }}
        onPointerUp={(e) => {
          if (!pointer || pointer.id !== e.pointerId || zoom()) return
          const dx = e.clientX - pointer.x,
            dy = e.clientY - pointer.y
          pointer = undefined
          if (Math.abs(dx) > 70 && Math.abs(dx) > Math.abs(dy) * 2)
            move(dx < 0 ? 1 : -1)
        }}
      >
        <Show keyed when={props.items[props.index]?.key + ":" + retry() + ":" + props.quality}>
          {(_key: string) => {
            const image = props.items[props.index]
            // Reset at the keyed image mount, before assigning src. A late
            // effect must not overwrite load events for a cached next image.
            batch(() => {
              setState("loading")
              setElapsed(0)
              setEnded(false)
            })
            const selected = image.media ? image.media.source(props.quality) : { url: image.src, bytes: image.size }
            const [url, setUrl] = createSignal(selected?.url)
            const controller = new AbortController()
            let element!: HTMLImageElement
            const position = savedPosition?.key === image.key ? savedPosition : { x: 0, y: 0 }
            let active = true
            let timeout: ReturnType<typeof setTimeout> | undefined
            const expire = () => {
              controller.abort()
              element?.removeAttribute("src")
              setState("error")
              setPlaying(false)
            }
            timeout = setTimeout(expire, readerImageTimeout(selected?.bytes ?? image.size))
            if (!selected) expire()
            onCleanup(() => {
              savedPosition = { key: image.key, x: stage.scrollLeft / Math.max(1, stage.scrollWidth - stage.clientWidth), y: stage.scrollTop / Math.max(1, stage.scrollHeight - stage.clientHeight) }
              active = false
              controller.abort()
              element?.removeAttribute("src")
              clearTimeout(timeout)
            })
            return (
              <img
                ref={element}
                src={url()}
                alt={image.name}
                decoding="async"
                draggable={false}
                onLoad={() => {
                  if (!active) return
                  clearTimeout(timeout)
                  setState("ready")
                  stage.scrollTo(position.x * Math.max(0, stage.scrollWidth - stage.clientWidth), position.y * Math.max(0, stage.scrollHeight - stage.clientHeight))
                }}
                onError={async () => {
                  if (!active) return
                  clearTimeout(timeout)
                  const next = await image.media?.recover(url() || "", controller.signal)
                  if (!active) return
                  if (!next) { setUrl(undefined); expire(); return }
                  timeout = setTimeout(expire, readerImageTimeout(next.bytes))
                  setUrl(next.url)
                }}
                onDblClick={() => setZoom(!zoom())}
              />
            )
          }}
        </Show>
        <Show when={state() === "loading"}>
          <span class="reader-status" role="status">
            {t("derivatives.loading_image")}
          </span>
        </Show>
      </div>
      <Show when={state() === "error"}>
        <p role="alert">
          {props.items[props.index]?.media?.blocked() ? t("derivatives.access_denied") : t("derivatives.image_failed")}
          <button
            type="button"
            onClick={() => {
              setState("loading")
              setRetry(retry() + 1)
            }}
          >
            {t("reader.retry")}
          </button>
          <Show when={!props.items[props.index]?.media?.blocked()}><a
            href={props.items[props.index]?.original || props.items[props.index]?.src}
            target="_blank"
            rel="noopener noreferrer"
          >
            {t("reader.open_original")}
          </a></Show>
        </p>
      </Show>
      <p class="reader-single-name">
        <span class="reader-single-counter">
          {props.index + 1} / {props.items.length}
        </span>{" "}
        · {props.items[props.index]?.name}
      </p>
    </section>
  )
}
