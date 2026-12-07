import "aplayer/dist/APlayer.min.css"
import "./audio.css"
import APlayer from "aplayer"
import { Box } from "@hope-ui/solid"
import { onCleanup, onMount } from "solid-js"
import { useLink, useRouter, useTitle } from "~/hooks"
import { getMainColor, getSetting, getSettingBool, objStore, password } from "~/store"
import { Obj, ObjType, type AudioMetadata, type PResp } from "~/types"
import { baseName, fsGet, fsList, pathDir, pathJoin, r } from "~/utils"

const Preview = () => {
  const { proxyLink, rawLink, previewPage } = useLink()
  const { searchParams, pathname, isShare } = useRouter()
  let audios: Obj[] = objStore.objs.filter((obj) => obj.type === ObjType.AUDIO)
  const needsSiblingLoad =
    audios.length === 0 && searchParams["from"] !== "search" && !isShare()
  if (audios.length === 0 || searchParams["from"] === "search") {
    audios = [objStore.obj]
  }
  let ap: any
  const objToAudio = (obj: Obj, pool: Obj[] = objStore.objs) => {
    let lrc = undefined
    const lrcObj = pool.find((o) => {
      return baseName(o.name) === baseName(obj.name) && o.name.endsWith(".lrc")
    })
    if (lrcObj) {
      lrc = proxyLink(lrcObj, true)
    }
    let cover = undefined
    const coverObj = pool.find((o) => {
      return (
        o.type === ObjType.IMAGE &&
        (baseName(o.name).toLowerCase() === baseName(obj.name).toLowerCase() ||
          baseName(o.name).toLowerCase() === "front" ||
          baseName(o.name).toLowerCase() === "cover" ||
          baseName(o.name).toLowerCase() === "folder")
      )
    })
    if (coverObj) {
      cover = rawLink(coverObj, true)
    } else {
      cover =
        obj.thumb ||
        getSetting("audio_cover") ||
        "https://res.oplist.org/logo/logo.svg"
    }
    const audio = {
      name: obj.name,
      artist: "",
      // Use objStore.raw_url for current file (has correct auth tokens from backend)
      // Use rawLink for other files in playlist
      url:
        obj.name === objStore.obj.name ? objStore.raw_url : rawLink(obj, true),
      cover: cover,
      lrc: lrc,
      cachedMetadata: obj.audio_metadata,
      metadataPath:
        obj.name === objStore.obj.name
          ? pathname()
          : pathJoin(pathDir(pathname()), obj.name),
    }
    if (objStore.provider === "NeteaseMusic") {
      const matched = obj.name.match(/((.+)\s-\s)?(.+)\.(mp3|flac)/)
      audio.artist = matched?.[2] || ""
      audio.name = matched?.[3] || obj.name
      const lrcURL = new URL(previewPage(obj).replace(/\.(mp3|flac)/, ".lrc"))
      audio.lrc = decodeURIComponent(lrcURL.pathname)
    }
    return audio
  }
  type Track = ReturnType<typeof objToAudio>
  const metadataByTrack = new WeakMap<Track, AudioMetadata>()
  const trackDetails = (track: Track) => {
    const tags = metadataByTrack.get(track) ?? track.cachedMetadata
    return {
      title: tags?.title || track.name,
      artist: tags?.artist || track.artist,
      album: tags?.album,
    }
  }
  const updateMediaSession = (track: Track) => {
    if (!("mediaSession" in navigator)) return
    const { title, artist, album } = trackDetails(track)
    navigator.mediaSession.metadata = new MediaMetadata({
      title,
      artist,
      album,
      artwork: [{ src: track.cover }],
    })
  }
  onMount(() => {
    let disposed = false
    let active: Track | undefined
    let request: AbortController | undefined
    onCleanup(() => {
      disposed = true
      request?.abort()
    })
    ap = new APlayer({
      container: document.querySelector("#audio-player"),
      mini: false,
      // Handle autoplay explicitly below so browser autoplay blocks never raise unhandled rejections.
      autoplay: false,
      theme: getMainColor(),
      loop: "all",
      order: "list",
      preload: "auto",
      volume: 1.0,
      mutex: true,
      listFolded: false,
      lrcType: objStore.provider === "NeteaseMusic" ? 1 : 3,
      audio: audios.map((o) => objToAudio(o)),
    })

    // Apply monkey patch to fix https://github.com/DIYgod/APlayer/issues/283
    const _switch = ap.lrc.switch
    const _update = ap.lrc.update
    ap.lrc.switch = (index: any) => {
      ap.lrc.update = () => {}
      _switch.call(ap.lrc, index)
      ap.lrc.update = _update
    }

    const setText = (element: HTMLElement | null, value: string) => {
      if (!element) return
      element.textContent = value
      element.title = value
    }
    const renderListRow = (track: Track, row?: HTMLElement) => {
      if (!row) return
      const { title, artist } = trackDetails(track)
      setText(row.querySelector(".aplayer-list-title"), title)
      setText(row.querySelector(".aplayer-list-author"), artist)
    }
    const renderCachedList = (start = 0) => {
      const rows = ap.container.querySelectorAll(".aplayer-list li")
      for (let index = start; index < ap.list.audios.length; index++) {
        const track: Track = ap.list.audios[index]
        if (track.cachedMetadata) renderListRow(track, rows[index])
      }
    }
    const renderTrack = (track: Track, index: number) => {
      const { title, artist } = trackDetails(track)
      setText(ap.template.title, title)
      setText(ap.template.author, artist ? ` - ${artist}` : "")
      renderListRow(track, ap.template.listOl.children[index])
      updateMediaSession(track)
    }
    const loadTrack = () => {
      if (disposed) return
      const index = ap.list.index
      const track: Track | undefined = ap.list.audios[index]
      if (!track) return
      if (track === active) return
      active = track
      request?.abort()
      renderTrack(track, index)
      if (track.cachedMetadata || metadataByTrack.has(track)) return
      const controller = new AbortController()
      request = controller
      const response: PResp<AudioMetadata> = r.post(
        "/fs/audio_metadata",
        { path: track.metadataPath, password: password() },
        { signal: controller.signal },
      )
      void response.then((result) => {
        if (disposed || controller.signal.aborted || result.code !== 200 || !result.data) return
        metadataByTrack.set(track, result.data)
        if (active === track) renderTrack(track, index)
      }).catch(() => {})
    }
    // APlayer emits listswitch before updating its current index and DOM.
    ap.on("listswitch", () => queueMicrotask(loadTrack))

    if (objStore.provider === "NeteaseMusic") {
      ap.on("loadstart", () => {
        const i = ap.list.index
        if (!ap.list.audios[i].lrc) return
        const lrcURL = ap.list.audios[i].lrc
        fsGet(lrcURL).then((resp) => {
          ap.lrc.async = true
          ap.lrc.parsed[i] = undefined
          ap.list.audios[i].lrc = resp.data.raw_url
          ap.lrc.switch(i) // fetch lrc into `parsed`
          ap.lrc.audios && (ap.list.audios[i].lrc = "")
          ap.lrc.async = false
        })
      })
    }
    const curIndex = audios.findIndex((obj) => obj.name === objStore.obj.name)
    if (curIndex !== -1) {
      ap.list.switch(curIndex)
    }
    renderCachedList()
    loadTrack()
    if (getSettingBool("audio_autoplay")) {
      const playPromise = ap.audio?.play?.()
      if (playPromise && typeof playPromise.catch === "function") {
        playPromise.catch(() => {
          // Browser blocked unmuted autoplay without user gesture; keep player ready.
          try {
            ap.pause()
          } catch {
            // Ignore cleanup race.
          }
        })
      }
    }
    if (needsSiblingLoad) {
      const dir = pathDir(pathname())
      void fsList(dir, password())
        .then((resp) => {
          if (disposed || resp.code !== 200) return
          const pool = resp.data.content || []
          const siblingAudios = pool.filter(
            (o) => !o.is_dir && o.type === ObjType.AUDIO && o.name !== objStore.obj.name,
          )
          if (siblingAudios.length > 0) {
            const firstSibling = ap.list.audios.length
            ap.list.add(siblingAudios.map((o) => objToAudio(o, pool)))
            renderCachedList(firstSibling)
          }
        })
        .catch(() => {})
    }
    if ("mediaSession" in navigator) {
      navigator.mediaSession.setActionHandler("seekto", (evt) =>
        ap.seek(evt.seekTime),
      )
      if (ap.list.audios.length > 1) {
        navigator.mediaSession.setActionHandler("previoustrack", () => {
          ap.skipBack()
        })
        navigator.mediaSession.setActionHandler("nexttrack", () => {
          ap.skipForward()
        })
      }
      ap.on("play", () => {
        const current = ap.list.audios[ap.list.index]
        useTitle(trackDetails(current).title)
        updateMediaSession(current)
      })
    }
  })
  onCleanup(() => {
    ap?.destroy()
  })
  return <Box w="$full" id="audio-player" />
}

export default Preview
