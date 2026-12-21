import { Button, Checkbox, createDisclosure, VStack } from "@hope-ui/solid"
import { createSignal, onCleanup } from "solid-js"
import { CgFolderAdd } from "solid-icons/cg"
import { ModalFolderChoose, FolderTreeHandler } from "~/components"
import { useFetch, usePath, useRouter, useT } from "~/hooks"
import {
  clearChangedHistory,
  hasSelectableTargets,
  objStore,
  selectedObjs,
  State,
  userCan,
} from "~/store"
import { StoreObj } from "~/types"
import {
  bus,
  fsCopy,
  fsMove,
  handleResp,
  joinBase,
  notify,
  pathJoin,
  TransferResult,
} from "~/utils"
import { uxText } from "~/utils/ux"
import { canUseSelectionAction } from "./operations"

export const CreateFolderButton = (props: { handler?: FolderTreeHandler }) => {
  if (!userCan("write_content")) return null
  const t = useT()
  return (
    <Button
      leftIcon={<CgFolderAdd />}
      size="sm"
      disabled={props.handler?.creating()}
      onClick={() => props.handler?.startCreateFolder()}
    >
      {t("home.toolbar.mkdir")}
    </Button>
  )
}

export const notifyTransferQueued = (
  action: "copy" | "move" | "decompress",
  details = "",
) => {
  const t = useT()
  notify.render(
    <a href={joinBase("/@manage/tasks", action)}>
      {t("home.toolbar." + action)} · {details}
      {uxText(
        "已提交后台任务，查看进度 →",
        "Queued. View progress →",
        "已提交背景任務，查看進度 →",
      )}
    </a>,
  )
}

export const notifyTransferResult = (
  action: "copy" | "move",
  result: TransferResult | null,
  message: string,
) => {
  const t = useT()
  const details: string[] = []
  if (result?.completed || (result?.completed === 0 && !result.tasks?.length)) {
    details.push(t(`home.transfer.${action}`, { count: result.completed }))
  }
  if (result?.skipped)
    details.push(t("home.transfer.skipped", { count: result.skipped }))
  if (result?.tasks?.length) {
    notifyTransferQueued(
      action,
      details.length ? details.join(" · ") + " · " : "",
    )
  } else if (result?.completed === 0) {
    notify.info(details.join(" · "))
  } else {
    notify.success(details.join(" · ") || message)
  }
}

const Transfer = (props: { action: "copy" | "move" }) => {
  const t = useT()
  const { isOpen, onOpen, onClose } = createDisclosure()
  const [loading, submit] = useFetch(props.action === "copy" ? fsCopy : fsMove)
  const { pathname, isShare } = useRouter()
  const { refresh } = usePath()
  const [policy, setPolicy] = createSignal<"cancel" | "overwrite" | "skip">(
    "cancel",
  )
  const [targets, setTargets] = createSignal<StoreObj[]>([])
  const [names, setNames] = createSignal<string[]>([])
  const [source, setSource] = createSignal("")
  const permitted = () =>
    !isShare() &&
    canUseSelectionAction(props.action) &&
    [State.Folder, State.FetchingMore].includes(objStore.state)
  const handler = (name: string) => {
    if (name !== props.action || !permitted() || loading()) return
    const selected = selectedObjs()
    if (!selected.length) return
    setSource(pathname())
    setTargets(selected)
    setNames(selected.map((obj) => obj.name))
    setPolicy("cancel")
    onOpen()
  }
  bus.on("tool", handler)
  onCleanup(() => bus.off("tool", handler))
  const validate = (dst: string) => {
    if (
      !permitted() ||
      pathname() !== source() ||
      !hasSelectableTargets(targets(), names())
    )
      return uxText(
        "目录、项目或权限已变化，请重新选择。",
        "Directory, items or permissions changed. Select again.",
        "目錄、項目或權限已變更，請重新選取。",
      )
    if (source() === dst)
      return uxText(
        "请选择其他目录。",
        "Choose a different directory.",
        "請選擇其他目錄。",
      )
    if (
      targets().some((obj) => {
        if (!obj.is_dir) return false
        const dir = pathJoin(source(), obj.name)
        return dst === dir || dst.startsWith(dir + "/")
      })
    )
      return uxText(
        "不能选择要操作的文件夹或它的子目录。",
        "Choose a destination outside the selected folders.",
        "不能選擇要操作的資料夾或它的子目錄。",
      )
  }
  return (
    <ModalFolderChoose
      header={t("home.toolbar.choose_dst_folder")}
      opened={isOpen()}
      onClose={onClose}
      loading={loading()}
      validate={validate}
      headerSlot={(handler) => <CreateFolderButton handler={handler} />}
      footerSlot={
        <VStack w="$full" spacing="$2">
          <Checkbox
            mr="auto"
            checked={policy() === "overwrite"}
            onChange={() =>
              setPolicy(policy() === "overwrite" ? "cancel" : "overwrite")
            }
          >
            {t("home.conflict_policy.overwrite_existing")}
          </Checkbox>
          <Checkbox
            mr="auto"
            checked={policy() === "skip"}
            onChange={() => setPolicy(policy() === "skip" ? "cancel" : "skip")}
          >
            {t("home.conflict_policy.skip_existing")}
          </Checkbox>
        </VStack>
      }
      onSubmit={async (dst) => {
        if (validate(dst) || loading()) return
        const resp = await submit(
          source(),
          dst,
          names(),
          policy() === "overwrite",
          policy() === "skip",
        )
        handleResp(resp, (result) => {
          clearChangedHistory(dst, names())
          if (props.action === "move") clearChangedHistory(source(), names())
          if (pathname() === source()) void refresh()
          onClose()
          notifyTransferResult(props.action, result, resp.message)
        })
      }}
    >
      <p style={{ "overflow-wrap": "anywhere", "margin-bottom": "0.5rem" }}>
        {t("home.toolbar." + props.action)} ·{" "}
        {names().length === 1
          ? names()[0]
          : uxText(
              `${names().length} 项`,
              `${names().length} items`,
              `${names().length} 項`,
            )}
      </p>
    </ModalFolderChoose>
  )
}

export const Copy = () => <Transfer action="copy" />
export const Move = () => <Transfer action="move" />
