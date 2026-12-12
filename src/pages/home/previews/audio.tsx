import "aplayer/dist/APlayer.min.css"
import "./audio.css"
import APlayer from "aplayer"
import axios from "axios"
import { Box } from "@hope-ui/solid"
import { createSignal, onCleanup, onMount } from "solid-js"
import { useLink, useRouter, useTitle } from "~/hooks"
import {
  getMainColor,
  getSetting,
  getSettingBool,
  objStore,
  password,
} from "~/store"
import {
  Obj,
  ObjType,
  type ArchiveObj,
  type AudioMetadata,
  type PResp,
} from "~/types"
import { baseName, fsGet, fsList, pathDir, pathJoin, r } from "~/utils"

// Preserve the first matching image in directory order. A shared cover also
// matches every later track, so no later images need indexing.
const indexAlbum = (pool: Obj[]) => {
  const lyrics = new Map<string, Obj>()
  const covers = new Map<string, Obj>()
  let sharedCover: Obj | undefined
  for (const obj of pool) {
    if (obj.is_dir) continue
    if (obj.name.endsWith(".lrc")) {
      lyrics.set(baseName(obj.name), obj)
    } else if (obj.type === ObjType.IMAGE && !sharedCover) {
      const key = baseName(obj.name).toLowerCase()
      if (key === "front" || key === "cover" || key === "folder") {
        sharedCover = obj
      } else if (!covers.has(key)) {
        covers.set(key, obj)
      }
    }
  }
  return (name: string) => {
    const key = baseName(name)
    return {
      lyrics: lyrics.get(key),
      cover: covers.get(key.toLowerCase()) ?? sharedCover,
    }
  }
}

const Preview = () => {
  const { proxyLink, rawLink, previewPage } = useLink()
  const { searchParams, pathname, isShare } = useRouter()
  const current = objStore.obj
  const directory = pathDir(pathname()) || "/"
  const archived = !!(current as ArchiveObj).archive
  const standalone = archived || searchParams["from"] === "search"
  const netease = objStore.provider === "NeteaseMusic"
  const pool = standalone ? [] : objStore.objs
  const isAudio = (obj: Obj) => !obj.is_dir && obj.type === ObjType.AUDIO
  const audios = pool.filter(isAudio)
  const curIndex = audios.findIndex((obj) => obj.name === current.name)
  const needsSiblingLoad = curIndex < 0 && !standalone && !isShare()
  const fallbackCover =
    getSetting("audio_cover") || "https://res.oplist.org/logo/logo.svg"
  const makeTracks = (files: Obj[], siblings: Obj[]) => {
    const lookup = indexAlbum(siblings)
    return files.map((obj) => {
      const { lyrics, cover } = lookup(obj.name)
      const matched = netease && obj.name.match(/((.+)\s-\s)?(.+)\.(mp3|flac)/)
      const isCurrent = obj.name === current.name
      return {
        // APlayer assigns name and artist to innerHTML on switch. Render all
        // user-supplied labels via textContent in renderTrack/renderListRow.
        name: " ",
        artist: " ",
        title: matched ? matched[3] : obj.name,
        performer: matched ? matched[2] || "" : "",
        url: isCurrent ? objStore.raw_url : rawLink(obj, true),
        cover: cover ? rawLink(cover, true) : obj.thumb || fallbackCover,
        lrc: lyrics && !netease ? proxyLink(lyrics, true) : undefined,
        neteaseLyrics: netease
          ? decodeURIComponent(
              new URL(previewPage(obj).replace(/\.(mp3|flac)/, ".lrc"))
                .pathname,
            )
          : undefined,
        cachedMetadata: obj.audio_metadata,
        metadataPath: isCurrent ? pathname() : pathJoin(directory, obj.name),
      }
    })
  }
  type Track = ReturnType<typeof makeTracks>[number]
  const tracks = makeTracks(curIndex < 0 ? [current] : audios, pool)
  const [title, setTitle] = createSignal(document.title)
  useTitle(title)
  const metadataByTrack = new WeakMap<Track, AudioMetadata>()
  const trackDetails = (track: Track) => {
    const tags = metadataByTrack.get(track) ?? track.cachedMetadata
    return {
      title: tags?.title || track.title,
      artist: tags?.artist || track.performer,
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
    const pending = axios.CancelToken.source()
    const ap = new APlayer({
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
      // In async mode APlayer requests /undefined for tracks without lyrics.
      lrcType: tracks[0].lrc ? 3 : 1,
      audio: tracks,
    })

    onCleanup(() => {
      disposed = true
      request?.abort()
      pending.cancel()
      // APlayer retries a failed track after two seconds, even after destroy.
      // Clear its queue first and release the empty src assigned by destroy.
      ap.list.clear()
      ap.destroy()
      ap.audio.removeAttribute("src")
      ap.audio.load()
    })

    // Apply monkey patch to fix https://github.com/DIYgod/APlayer/issues/283
    const _switch = ap.lrc.switch
    const _update = ap.lrc.update
    const setLyricsMode = (index: number) => {
      ap.lrc.async = !!ap.list.audios[index].lrc
      ap.container.classList.toggle("aplayer-withlrc", ap.lrc.async)
    }
    setLyricsMode(0)
    ap.lrc.switch = (index: number) => {
      setLyricsMode(index)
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
    const renderList = (start = 0) => {
      const rows = ap.container.querySelectorAll(".aplayer-list li")
      for (let index = start; index < ap.list.audios.length; index++) {
        const track: Track = ap.list.audios[index]
        renderListRow(track, rows[index])
      }
    }
    const renderTrack = (track: Track, index: number) => {
      const { title, artist } = trackDetails(track)
      setText(ap.template.title, title)
      setText(ap.template.author, artist ? ` - ${artist}` : "")
      renderListRow(track, ap.template.listOl.children[index])
      if (!ap.audio.paused) setTitle(title)
      updateMediaSession(track)
    }
    const loadTrack = () => {
      if (disposed) return
      const index = ap.list.index
      const track: Track | undefined = ap.list.audios[index]
      if (!track) return
      renderTrack(track, index)
      if (track === active) return
      active = track
      request?.abort()
      if (archived || track.cachedMetadata || metadataByTrack.has(track)) return
      const controller = new AbortController()
      request = controller
      const response: PResp<AudioMetadata> = r.post(
        "/fs/audio_metadata",
        { path: track.metadataPath, password: password() },
        { signal: controller.signal },
      )
      void response
        .then((result) => {
          if (
            disposed ||
            controller.signal.aborted ||
            result.code !== 200 ||
            !result.data
          )
            return
          metadataByTrack.set(track, result.data)
          if (active === track) renderTrack(track, index)
        })
        .catch(() => {})
    }
    // APlayer emits listswitch before updating its current index and DOM.
    ap.on("listswitch", () => queueMicrotask(loadTrack))

    if (netease) {
      ap.on("loadstart", () => {
        if (disposed) return
        const index = ap.list.index
        const track: Track = ap.list.audios[index]
        if (!track.neteaseLyrics || track.lrc) return
        void fsGet(track.neteaseLyrics, password(), pending.token).then(
          (resp) => {
            if (disposed || resp.code !== 200 || ap.list.index !== index) return
            track.lrc = resp.data.raw_url
            ap.lrc.parsed[index] = undefined
            ap.lrc.switch(index)
          },
        )
      })
    }
    if (curIndex > 0) ap.list.switch(curIndex)
    renderList()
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
    const enablePlaylistControls = () => {
      if (!("mediaSession" in navigator) || ap.list.audios.length < 2) return
      navigator.mediaSession.setActionHandler("previoustrack", () =>
        ap.skipBack(),
      )
      navigator.mediaSession.setActionHandler("nexttrack", () =>
        ap.skipForward(),
      )
    }
    if ("mediaSession" in navigator) {
      navigator.mediaSession.setActionHandler("seekto", (evt) =>
        ap.seek(evt.seekTime),
      )
      enablePlaylistControls()
      onCleanup(() => {
        navigator.mediaSession.setActionHandler("seekto", null)
        navigator.mediaSession.setActionHandler("previoustrack", null)
        navigator.mediaSession.setActionHandler("nexttrack", null)
        navigator.mediaSession.metadata = null
      })
    }
    ap.on("play", () => {
      if (disposed) return
      const track = ap.list.audios[ap.list.index]
      setTitle(trackDetails(track).title)
      updateMediaSession(track)
    })
    if (needsSiblingLoad) {
      void fsList(directory, password(), 1, 0, false, pending.token).then(
        (resp) => {
          if (disposed || resp.code !== 200) return
          const siblings = resp.data.content || []
          const others = siblings.filter(
            (o) => isAudio(o) && o.name !== current.name,
          )
          const [first, ...rest] = makeTracks([current, ...others], siblings)
          // Enrich the playing track in place so a direct link keeps its position.
          const playing: Track = ap.list.audios[0]
          if (first.cover !== playing.cover) {
            playing.cover = first.cover
            ap.template.pic.style.backgroundImage = `url(${JSON.stringify(first.cover)})`
            updateMediaSession(playing)
          }
          if (first.lrc && !playing.lrc) {
            playing.lrc = first.lrc
            ap.lrc.parsed[0] = undefined
            ap.lrc.switch(0)
          }
          if (rest.length) {
            ap.list.add(rest)
            renderList(1)
            enablePlaylistControls()
          }
        },
      )
    }
  })
  return <Box w="$full" id="audio-player" />
}

export default Preview
