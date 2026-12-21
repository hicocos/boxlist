import { Checkbox } from "@hope-ui/solid"
import { createSignal, onCleanup, Show } from "solid-js"
import { ModalInput } from "~/components"
import { useFetch, usePath, useRouter, useT } from "~/hooks"
import {
  clearChangedHistory,
  hasSelectableTargets,
  objStore,
  selectedObjs,
  userCan,
} from "~/store"
import type { StoreObj } from "~/types"
import {
  bus,
  fsRename,
  handleRespWithNotifySuccess,
  notify,
  pathJoin,
} from "~/utils"
import { uxText } from "~/utils/ux"

export const Rename = () => {
  const t = useT()
  const [loading, ok] = useFetch(fsRename)
  const { pathname, isShare } = useRouter()
  const { refresh } = usePath()
  const [overwrite, setOverwrite] = createSignal(false)
  const [target, setTarget] = createSignal<{
    obj: StoreObj
    name: string
    dir: string
  }>()
  const permitted = () => !isShare() && objStore.write && userCan("rename")
  const handler = (name: string) => {
    if (name !== "rename" || !permitted() || loading()) return
    const selected = selectedObjs()
    if (selected.length > 1) {
      bus.emit("tool", "batchRename")
      return
    }
    const obj = selected[0]
    if (!obj) return
    setOverwrite(false)
    setTarget({ obj, name: obj.name, dir: pathname() })
  }
  bus.on("tool", handler)
  onCleanup(() => bus.off("tool", handler))
  return (
    <Show when={target()} keyed>
      {({ obj, name, dir }) => (
        <ModalInput
          title="home.toolbar.input_new_name"
          validateFilename
          footerSlot={
            <Checkbox
              mr="auto"
              checked={overwrite()}
              onChange={() => setOverwrite(!overwrite())}
            >
              {t("home.conflict_policy.overwrite_existing")}
            </Checkbox>
          }
          isRenamingFile={!obj.is_dir}
          opened
          onClose={() => {
            if (!loading()) setTarget()
          }}
          defaultValue={name}
          loading={loading()}
          onSubmit={async (next) => {
            if (next === name) {
              setTarget()
              return
            }
            if (
              !permitted() ||
              pathname() !== dir ||
              !hasSelectableTargets([obj], [name])
            ) {
              setTarget()
              notify.warning(
                uxText(
                  "目录、项目或权限已变化，请重新选择。",
                  "Directory, items or permissions changed. Select again.",
                  "目錄、項目或權限已變更，請重新選取。",
                ),
              )
              return
            }
            const resp = await ok(pathJoin(dir, name), next, overwrite())
            handleRespWithNotifySuccess(resp, () => {
              clearChangedHistory(dir, [name, next])
              if (pathname() === dir) void refresh()
              setTarget()
            })
          }}
        />
      )}
    </Show>
  )
}
