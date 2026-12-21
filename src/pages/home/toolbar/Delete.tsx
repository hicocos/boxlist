import {
  Modal,
  ModalOverlay,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
  Button,
  createDisclosure,
  Text,
} from "@hope-ui/solid"
import { createMemo, createSignal, For, onCleanup, Show } from "solid-js"
import { useFetch, usePath, useRouter, useT } from "~/hooks"
import {
  clearChangedHistory,
  hasSelectableTargets,
  me,
  selectAll,
  objStore,
  selectedObjs,
  State,
  userCan,
} from "~/store"
import { StoreObj, UserRole } from "~/types"
import { bus, fsRemove, handleResp } from "~/utils"
import { uxText } from "~/utils/ux"

export const Delete = () => {
  const t = useT()
  const { isOpen, onOpen, onClose } = createDisclosure()
  const [loading, ok] = useFetch(fsRemove)
  const { refresh } = usePath()
  const { pathname, isShare } = useRouter()
  const [targets, setTargets] = createSignal<StoreObj[]>([])
  const [names, setNames] = createSignal<string[]>([])
  const [shown, setShown] = createSignal(5)
  const folders = createMemo(() => targets().filter((obj) => obj.is_dir).length)
  const files = () => names().length - folders()
  const [directory, setDirectory] = createSignal("")
  const background = () => me().role !== UserRole.GUEST
  const permitted = () =>
    !isShare() &&
    !!objStore.write &&
    userCan("delete") &&
    [State.Folder, State.FetchingMore].includes(objStore.state)
  const valid = () =>
    permitted() &&
    pathname() === directory() &&
    hasSelectableTargets(targets(), names())
  const close = () => {
    if (!loading()) onClose()
  }
  const handler = (name: string) => {
    if (name !== "delete" || !permitted() || loading()) return
    const selected = selectedObjs()
    if (!selected.length) return
    setTargets([...selected])
    setNames(selected.map((obj) => obj.name))
    setShown(5)
    setDirectory(pathname())
    onOpen()
  }
  bus.on("tool", handler)
  onCleanup(() => bus.off("tool", handler))
  return (
    <Modal
      blockScrollOnMount={false}
      opened={isOpen()}
      onClose={close}
      initialFocus="#delete-cancel"
      size={{ "@initial": "xs", "@md": "md" }}
    >
      <ModalOverlay />
      <ModalContent maxW="min(480px, calc(100vw - 24px))">
        <ModalHeader>
          {uxText(
            `删除 ${names().length} 个项目？`,
            `Delete ${names().length} items?`,
            `刪除 ${names().length} 個項目？`,
          )}
        </ModalHeader>
        <ModalBody maxH="55vh" overflowY="auto">
          <p>
            {background()
              ? uxText(
                  "服务器将在后台删除所选内容。关闭网页后仍会继续，可在「管理 → 任务 → 删除」查看进度。",
                  "Deletion continues on the server after you close this page. Track it in Manage → Tasks → Delete.",
                  "伺服器將在背景刪除所選內容。關閉網頁後仍會繼續，可在「管理 → 任務 → 刪除」查看進度。",
                )
              : t("home.toolbar.delete-tips")}
          </p>
          <Text my="$2">
            {uxText(
              `${folders()} 个文件夹，${files()} 个文件`,
              `${folders()} folders, ${files()} files`,
              `${folders()} 個資料夾，${files()} 個檔案`,
            )}
          </Text>
          <ul style={{ "padding-left": "1.2em", "overflow-wrap": "anywhere" }}>
            <For each={names().slice(0, 5)}>{(name) => <li>{name}</li>}</For>
          </ul>
          <Show when={names().length > 5}>
            <details onToggle={(e) => setShown(e.currentTarget.open ? 105 : 5)}>
              <summary style={{ "min-height": "44px", cursor: "pointer" }}>
                {uxText(
                  `查看其余 ${names().length - 5} 项`,
                  `Show ${names().length - 5} more items`,
                  `查看其餘 ${names().length - 5} 項`,
                )}
              </summary>
              <ul
                style={{ "padding-left": "1.2em", "overflow-wrap": "anywhere" }}
              >
                <For each={names().slice(5, shown())}>
                  {(name) => <li>{name}</li>}
                </For>
              </ul>
              <Show when={shown() < names().length}>
                <Button
                  size="sm"
                  colorScheme="neutral"
                  onClick={() => setShown((n) => n + 100)}
                >
                  {uxText("显示更多", "Show more", "顯示更多")}
                </Button>
              </Show>
            </details>
          </Show>
          <Show when={!valid()}>
            <Text color="$danger11" role="alert">
              {uxText(
                "目录、项目或权限已变化，请重新选择。",
                "Directory, items or permissions changed. Select again.",
                "目錄、項目或權限已變更，請重新選取。",
              )}
            </Text>
          </Show>
        </ModalBody>
        <ModalFooter gap="$2">
          <Button
            id="delete-cancel"
            onClick={close}
            disabled={loading()}
            colorScheme="neutral"
            data-glass-cta="secondary"
          >
            {t("global.cancel")}
          </Button>
          <Button
            colorScheme="danger"
            data-glass-cta="danger"
            loading={loading()}
            disabled={!valid() || loading()}
            onClick={async () => {
              if (!valid() || loading()) return
              const owner = me().id
              const resp = await ok(directory(), [...names()], background())
              if (owner !== me().id) return
              handleResp(resp, (task) => {
                clearChangedHistory(directory(), names())
                if (task) bus.emit("removal", task)
                if (pathname() === directory()) {
                  if (valid()) selectAll(false)
                  if (!task) void refresh(false, true)
                }
                onClose()
              })
            }}
          >
            {uxText(
              `删除 ${names().length} 项`,
              `Delete ${names().length} items`,
              `刪除 ${names().length} 項`,
            )}
          </Button>
        </ModalFooter>
      </ModalContent>
    </Modal>
  )
}
