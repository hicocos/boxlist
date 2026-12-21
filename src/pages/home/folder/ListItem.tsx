import {
  Progress,
  ProgressIndicator,
  ProgressLabel,
} from "@hope-ui/solid"
import { useContextMenu } from "solid-contextmenu"
import { type Accessor, Show } from "solid-js"
import { Dynamic } from "solid-js/web"
import { LinkWithBase } from "~/components"
import { usePath, useRouter } from "~/hooks"
import {
  checkboxOpen,
  getSettingBool,
  getFilenameOverflow,
  OrderBy,
  selectObj,
} from "~/store"
import { ObjType, StoreObj } from "~/types"
import {
  bus,
  formatDate,
  getFileSize,
  showDiskUsage,
  usedPercentage,
  toReadableUsage,
  nearlyFull,
} from "~/utils"
import { getIconByObj } from "~/utils/icon"
import { useSelectWithMouse, useFolderVisibility } from "./helper"
import { FileName } from "./FileName"
import { uxText } from "~/utils/ux"

export interface Col {
  name: OrderBy
  textAlign: "left" | "right"
  w: string
}

export const cols: Col[] = [
  { name: "name", textAlign: "left", w: "var(--file-name-width)" },
  { name: "size", textAlign: "right", w: "var(--file-size-width)" },
  { name: "modified", textAlign: "right", w: "var(--file-modified-width)" },
]

// One set of router and selection handlers per list, shared by every row.
export const useListItem = (
  selection: ReturnType<typeof useSelectWithMouse>,
) => {
  const isVisible = useFolderVisibility()
  const { setPathAs } = usePath()
  const { show } = useContextMenu({ id: 1 })
  const { pushHref, to } = useRouter()
  const { openWithDoubleClick, restoreSelectionCache, handleItemClick } =
    selection
  return (obj: StoreObj, index: Accessor<number>) => (
    <Show when={isVisible(obj)}>
      <div class="ux-file-row">
        <LinkWithBase
          classList={{ selected: !!obj.selected }}
          class="list-item viselect-item file-link"
          data-index={index()}
          data-name={obj.name}
          href={pushHref(obj.name)}
          on:dblclick={(e: MouseEvent) => {
            if (
              e.ctrlKey ||
              e.metaKey ||
              e.shiftKey ||
              e.altKey ||
              !openWithDoubleClick()
            )
              return
            selectObj(obj, true, true)
            to(pushHref(obj.name))
          }}
          on:click={(e: MouseEvent) => handleItemClick(e, obj)}
          onMouseEnter={() => {
            setPathAs(obj.name, obj.is_dir, true)
          }}
          onContextMenu={(e: MouseEvent) => {
            selectObj(obj, true, true)
            show(e, { props: obj })
          }}
        >
          <div class="name-box">
            <Show when={checkboxOpen()}>
              <label
                class="file-checkbox"
                on:mousedown={(e) => e.stopPropagation()}
                on:click={(e) => e.stopPropagation()}
              >
                <input
                  type="checkbox"
                  aria-label={`${uxText("选择", "Select", "選取")}: ${obj.name}`}
                  checked={!!obj.selected}
                  onChange={(e) => selectObj(obj, e.currentTarget.checked)}
                />
                <span aria-hidden="true" />
              </label>
            </Show>
            <Dynamic
              component={getIconByObj(obj)}
              class="icon"
              style={{ cursor: obj.type === ObjType.IMAGE ? "pointer" : "inherit" }}
              on:click={(e: MouseEvent) => {
                if (obj.type !== ObjType.IMAGE) return
                if (e.ctrlKey || e.metaKey || e.shiftKey) return
                if (!restoreSelectionCache()) return
                bus.emit("gallery", obj.name)
                e.preventDefault()
                e.stopPropagation()
              }}
            />
            <FileName name={obj.name} mode={getFilenameOverflow()} />
          </div>
          <Show
            fallback={
              <span class="size">
                {obj.directory_size_known && obj.size === 0
                  ? "0 B"
                  : getFileSize(obj.size)}
              </span>
            }
            when={showDiskUsage(obj.mount_details)}
          >
            <Show
              fallback={
                <span class="size">{toReadableUsage(obj.mount_details!)}</span>
              }
              when={!getSettingBool("show_disk_usage_in_plain_text")}
            >
              <Progress
                w={cols[1].w}
                class="disk-usage-percentage"
                trackColor="$info3"
                rounded="$full"
                size="md"
                value={usedPercentage(obj.mount_details!)}
              >
                <ProgressIndicator
                  color={nearlyFull(obj.mount_details!) ? "$danger6" : "$info6"}
                  rounded="$md"
                />
                <ProgressLabel class="disk-usage-text">
                  {toReadableUsage(obj.mount_details!)}
                </ProgressLabel>
              </Progress>
            </Show>
          </Show>
          <span class="modified">{formatDate(obj.modified)}</span>
        </LinkWithBase>
      </div>
    </Show>
  )
}
