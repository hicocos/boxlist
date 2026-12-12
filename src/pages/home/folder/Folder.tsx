import {
  batch,
  lazy,
  createEffect,
  createMemo,
  createSignal,
  onCleanup,
  Switch,
  Match,
  Show,
  on,
  untrack,
  For,
} from "solid-js"
import {
  allChecked,
  checkboxOpen,
  isIndeterminate,
  layout,
  local,
  objStore,
  OrderBy,
  selectAll,
  selectedMsg,
  sortObjs,
} from "~/store"
import { ContextMenu } from "./context-menu"
import { Pager } from "./Pager"
import { useLink, useRouter, useT } from "~/hooks"
import { ObjType } from "~/types"
import { bus, notify } from "~/utils"
import type { createFolderGallery } from "./gallery"
import { Button } from "@hope-ui/solid"
import { ThumbnailContext } from "~/components/DerivativeThumbnail"
import { useDirectoryThumbnails } from "./derivative-thumbnails"
import { ItemCheckbox, useFolderVisibility } from "./helper"
import { GalleryEntry, ReaderEntry } from "../reader-entry"
import { loadSortState, saveSortState } from "~/utils/file-sort"
import { uxText } from "~/utils/ux"

const ListLayout = lazy(() => import("./List"))
const GridLayout = lazy(() => import("./Grid"))
const ImageLayout = lazy(() => import("./Images"))

const sortFields: OrderBy[] = ["name", "size", "modified"]

const Folder = () => {
  const { rawLink } = useLink()
  const { pathname } = useRouter()
  const thumbnails = useDirectoryThumbnails()
  const isVisible = useFolderVisibility()
  const [refreshing, setRefreshing] = createSignal(false)
  const [refreshError, setRefreshError] = createSignal(false)
  const [gridOrder, setGridOrder] = createSignal<OrderBy | undefined>()
  const [gridReverse, setGridReverse] = createSignal(false)

  createEffect(
    on([pathname, () => objStore.objs.length, layout], ([, length, curLayout]) => {
      if (curLayout === "list") return
      const saved = loadSortState(pathname())
      untrack(() => {
        if (saved) {
          setGridOrder(saved.orderBy)
          setGridReverse(saved.reverse)
          if (length) sortObjs(saved.orderBy, saved.reverse)
        } else {
          setGridOrder(undefined)
          setGridReverse(false)
        }
      })
    }),
  )

  const applyGridSort = (field: OrderBy) => {
    const nextReverse = gridOrder() === field ? !gridReverse() : false
    batch(() => {
      setGridOrder(field)
      setGridReverse(nextReverse)
    })
    saveSortState(pathname(), { orderBy: field, reverse: nextReverse })
    sortObjs(field, nextReverse)
  }
  const refreshController = new AbortController()
  const refreshVisible = async () => {
    if (refreshing()) return
    setRefreshing(true)
    setRefreshError(false)
    const names = new Set<string>()
    document.querySelectorAll<HTMLElement>(".grid-item[data-name], .image-item[data-name]").forEach(element => {
      const rect = element.getBoundingClientRect()
      if (rect.bottom >= 0 && rect.top <= innerHeight && element.dataset.name) names.add(element.dataset.name)
    })
    try {
      const success = await thumbnails.refreshVisible([...names], refreshController.signal)
      if (!refreshController.signal.aborted) setRefreshError(!success)
    } finally { if (!refreshController.signal.aborted) setRefreshing(false) }
  }
  const images = createMemo(() =>
    objStore.objs.filter((obj) => obj.type === ObjType.IMAGE && isVisible(obj)),
  )

  let gallery: ReturnType<typeof createFolderGallery> | undefined
  let galleryRequest = 0
  const clearGallery = () => {
    galleryRequest++
    gallery?.destroy()
    gallery = undefined
  }
  createEffect(
    on(
      [images, thumbnails.revision, () => local["show_gallery_thumbnails"]],
      clearGallery,
    ),
  )
  const openGallery = async (name: string) => {
    const index = images().findIndex((obj) => obj.name === name)
    if (index < 0) return
    if (!gallery) {
      const request = ++galleryRequest
      const module = await import("./gallery").catch(() => undefined)
      if (request !== galleryRequest) return
      if (!module) {
        notify.error(
          uxText(
            "画廊加载失败，请重试。",
            "Could not load the gallery. Please try again.",
            "畫廊載入失敗，請重試。",
          ),
        )
        return
      }
      gallery = module.createFolderGallery(
        images(),
        rawLink,
        thumbnails,
        local["show_gallery_thumbnails"] === "visible",
      )
    }
    gallery.open(index)
  }
  bus.on("gallery", openGallery)
  onCleanup(() => {
    bus.off("gallery", openGallery)
    refreshController.abort()
    clearGallery()
  })
  const t = useT()
  return (
    <ThumbnailContext.Provider value={thumbnails}>
      <Show when={layout() === "grid" || layout() === "image"}>
        <div class="folder-view-bar" data-selection-ignore>
          <div class="folder-view-bar-left">
            <Show when={checkboxOpen()}>
              <ItemCheckbox
                aria-label={uxText(
                  "选择全部可见的已加载项目",
                  "Select all visible loaded items",
                  "選取全部可見的已載入項目",
                )}
                checked={allChecked()}
                indeterminate={isIndeterminate()}
                onChange={(e: any) => {
                  selectAll(e.target.checked as boolean)
                }}
              />
              <Show when={selectedMsg()}>
                <span class="folder-view-selected">{selectedMsg()}</span>
              </Show>
            </Show>
            <div class="folder-sort-group" role="group" aria-label={uxText("排序", "Sort", "排序")}>
              <For each={sortFields}>
                {(field) => (
                  <button
                    type="button"
                    class="folder-sort-pill"
                    aria-pressed={gridOrder() === field}
                    onClick={() => applyGridSort(field)}
                  >
                    <span>{t(`home.obj.${field}`)}</span>
                    <Show when={gridOrder() === field}>
                      <span aria-hidden="true">{gridReverse() ? "↓" : "↑"}</span>
                    </Show>
                  </button>
                )}
              </For>
            </div>
            <span class="directory-entry-group">
              <ReaderEntry />
              <GalleryEntry />
            </span>
          </div>
          <div class="folder-view-bar-right">
            <Button
              size="xs"
              data-glass-cta="secondary"
              loading={refreshing()}
              onClick={refreshVisible}
            >
              {t("derivatives.refresh_visible")}
            </Button>
            <Show when={refreshError()}>
              <span class="folder-view-error" role="status">
                {t("derivatives.refresh_failed")}
              </span>
            </Show>
          </div>
        </div>
      </Show>
      <Switch>
        <Match when={layout() === "list"}>
          <ListLayout />
        </Match>
        <Match when={layout() === "grid"}>
          <GridLayout />
        </Match>
        <Match when={layout() === "image"}>
          <ImageLayout images={images()} />
        </Match>
      </Switch>
      <Pager />
      <ContextMenu />
    </ThumbnailContext.Provider>
  )
}

export default Folder
