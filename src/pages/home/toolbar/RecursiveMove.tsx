import {
  Button,
  createDisclosure,
  HStack,
  Modal,
  ModalBody,
  ModalContent,
  ModalFooter,
  ModalHeader,
  ModalOverlay,
  SimpleOption,
  SimpleSelect,
} from "@hope-ui/solid"
import { ModalFolderChoose } from "~/components"
import { useFetch, usePath, useRouter, useT } from "~/hooks"
import { bus, fsRecursiveMove, handleResp } from "~/utils"
import {
  clearChangedHistory,
  clearHistory,
  objStore,
  State,
  userCan,
} from "~/store"
import { uxText } from "~/utils/ux"
import { createSignal, onCleanup } from "solid-js"
import { CreateFolderButton, notifyTransferResult } from "./CopyMove"

export const RecursiveMove = () => {
  const {
    isOpen: isConfirmModalOpen,
    onOpen: openConfirmModal,
    onClose: closeConfirmModal,
  } = createDisclosure()
  const { isOpen, onOpen, onClose } = createDisclosure()
  const [loading, ok] = useFetch(fsRecursiveMove)
  const { pathname, isShare } = useRouter()
  const [source, setSource] = createSignal("")
  const permitted = () =>
    !isShare() &&
    objStore.state === State.Folder &&
    objStore.write &&
    userCan("move")
  const valid = () => permitted() && pathname() === source()
  const { refresh } = usePath()
  const [conflictPolicy, setConflictPolicy] = createSignal("cancel")
  const handler = (name: string) => {
    if (name === "recursiveMove" && permitted() && !loading()) {
      setSource(pathname())
      openConfirmModal()
      setConflictPolicy("cancel")
    }
  }
  bus.on("tool", handler)
  onCleanup(() => {
    bus.off("tool", handler)
  })
  const t = useT()
  return (
    <>
      <Modal
        blockScrollOnMount={false}
        opened={isConfirmModalOpen()}
        onClose={() => closeConfirmModal()}
        size={{
          "@initial": "xs",
          "@md": "md",
        }}
      >
        <ModalOverlay />
        <ModalContent>
          <ModalHeader>{t("home.toolbar.recursive_move")}</ModalHeader>
          <ModalBody>
            <p>{t("home.toolbar.recursive_move_directory-tips")}</p>
            <p style={{ "overflow-wrap": "anywhere" }}>{source()}</p>
          </ModalBody>
          <ModalFooter display="flex" gap="$2">
            <Button onClick={() => closeConfirmModal()} colorScheme="neutral">
              {t("global.cancel")}
            </Button>
            <Button
              disabled={!valid()}
              onClick={() => {
                closeConfirmModal()
                onOpen()
              }}
              colorScheme="danger"
            >
              {t("global.confirm")}
            </Button>
          </ModalFooter>
        </ModalContent>
      </Modal>

      <ModalFolderChoose
        header={t("home.toolbar.choose_dst_folder")}
        opened={isOpen()}
        onClose={onClose}
        loading={loading()}
        validate={() => (valid() ? undefined : t("home.transfer.changed"))}
        headerSlot={(handler) => <CreateFolderButton handler={handler} />}
        footerSlot={
          <HStack mr="auto" flex="0.8" spacing="$1">
            <SimpleSelect
              value={conflictPolicy()}
              onChange={(value) => setConflictPolicy(value)}
            >
              <SimpleOption value="cancel">
                {t("home.conflict_policy.cancel_if_exists")}
              </SimpleOption>
              <SimpleOption value="overwrite">
                {t("home.conflict_policy.overwrite_existing")}
              </SimpleOption>
              <SimpleOption value="skip">
                {t("home.conflict_policy.skip_existing")}
              </SimpleOption>
            </SimpleSelect>
          </HStack>
        }
        onSubmit={async (dst) => {
          if (!valid() || loading()) return
          const dir = source()
          const resp = await ok(dir, dst, conflictPolicy())
          handleResp(resp, (result) => {
            clearHistory(dst)
            clearChangedHistory(dir, "all")
            if (pathname() === dir) void refresh()
            onClose()
            notifyTransferResult("move", result, resp.message)
          })
        }}
      >
        <p style={{ "overflow-wrap": "anywhere" }}>
          {t("home.toolbar.recursive_move")} · {source()}
        </p>
        <p style={{ "margin-bottom": "0.5rem", "font-size": "0.875rem" }}>
          {uxText(
            "“覆盖”仅替换目标目录已有的文件。多个来源同名时，请选“跳过”或先改名。",
            "Overwrite only replaces files already in the destination. For duplicate source names, choose Skip or rename them first.",
            "「覆蓋」僅取代目標目錄已有的檔案。多個來源同名時，請選「略過」或先改名。",
          )}
        </p>
      </ModalFolderChoose>
    </>
  )
}
