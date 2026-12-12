import {
  Icon,
  Progress,
  ProgressIndicator,
  ProgressLabel,
} from "@hope-ui/solid"
import { useContextMenu } from "solid-contextmenu"
import { type Accessor, Show } from "solid-js"
import { LinkWithBase } from "~/components"
import { usePath, useRouter } from "~/hooks"
import {
  checkboxOpen,
  getMainColor,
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
import { ItemCheckbox, useSelectWithMouse, useFolderVisibility } from "./helper"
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
              <ItemCheckbox
                on:mousedown={(e: MouseEvent) => {
                  e.stopPropagation()
                }}
                on:click={(e: MouseEvent) => {
                  e.stopPropagation()
                }}
                aria-label={`${uxText("选择", "Select", "選取")}: ${obj.name}`}
                checked={!!obj.selected}
                onChange={(e: any) => {
                  selectObj(obj, e.target.checked)
                }}
              />
            </Show>
            <Icon
              class="icon"
              boxSize="$6"
              color={getMainColor()}
              as={getIconByObj(obj)}
              mr="$1"
              cursor={obj.type !== ObjType.IMAGE ? "inherit" : "pointer"}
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
