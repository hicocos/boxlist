import lightGallery from "lightgallery"
import lgThumbnail from "lightgallery/plugins/thumbnail"
import lgZoom from "lightgallery/plugins/zoom"
import lgAutoplay from "lightgallery/plugins/autoplay"
import lgFullscreen from "lightgallery/plugins/fullscreen"
import "lightgallery/css/lightgallery-bundle.css"
import "./gallery.css"
import type { Obj } from "~/types"
import {
  createDerivativeMedia,
  type DerivativeMedia,
} from "~/utils/derivative-policy"
import { probeDerivative } from "~/utils/derivatives"
import type { useDirectoryThumbnails } from "./derivative-thumbnails"

const emptyThumb =
  "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='80' height='60'%3E%3C/svg%3E"

export function createFolderGallery(
  images: Obj[],
  rawLink: (obj: Obj, encodeAll: boolean) => string,
  thumbnails: ReturnType<typeof useDirectoryThumbnails>,
  showThumbnails: boolean,
) {
  const sources = new Map<string, DerivativeMedia>()
  const controller = new AbortController()
  const thumbnailError = async (event: Event) => {
    const image = event.target
    if (
      !(image instanceof HTMLImageElement) ||
      !image.closest(".openlist-folder-gallery .lg-thumb-item")
    )
      return
    const url = image.getAttribute("src") || ""
    const media = sources.get(url)
    if (!media) return
    const next = await media.recover(url, controller.signal)
    if (controller.signal.aborted || !image.isConnected) return
    if (next) sources.set(next.url, media)
    image.src = next?.url || emptyThumb
  }
  const thumbnailFor = (obj: Obj) => {
    if (!showThumbnails) return emptyThumb
    const media = createDerivativeMedia({
      profile: "thumb",
      probe: probeDerivative,
      derivatives: thumbnails.derivatives(obj.name) ?? obj.derivatives,
      upstream: obj.thumb,
      refresh: (signal) => thumbnails.refresh(obj.name, signal),
    })
    const thumb = media.source()?.url
    if (thumb) sources.set(thumb, media)
    return thumb || emptyThumb
  }
  const caption = document.createElement("h4")
  const gallery = lightGallery(document.createElement("div"), {
    addClass: "lightgallery-container openlist-folder-gallery",
    dynamic: true,
    thumbnail: showThumbnails,
    plugins: [lgZoom, lgThumbnail, lgAutoplay, lgFullscreen],
    actualSize: true,
    showZoomInOutIcons: false,
    closable: true,
    showCloseIcon: true,
    mobileSettings: {
      controls: false,
      showCloseIcon: true,
      download: false,
    },
    dynamicEl: images.map((obj) => {
      caption.textContent = obj.name
      return {
        src: rawLink(obj, true),
        thumb: thumbnailFor(obj),
        subHtml: caption.outerHTML,
      }
    }),
  })
  if (sources.size) document.addEventListener("error", thumbnailError, true)
  return {
    open: (index: number) => gallery.openGallery(index),
    destroy() {
      controller.abort()
      document.removeEventListener("error", thumbnailError, true)
      gallery.destroy()
    },
  }
}
