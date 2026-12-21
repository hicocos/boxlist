import {
  Button,
  Modal,
  ModalBody,
  ModalContent,
  ModalFooter,
  ModalHeader,
  ModalOverlay,
  createDisclosure,
} from "@hope-ui/solid"
import { useFetch, usePath, useRouter, useT } from "~/hooks"
import { bus, fsRemoveEmptyDirectory, handleResp, notify } from "~/utils"
import { createSignal, onCleanup } from "solid-js"
import { clearChangedHistory, objStore, State, userCan } from "~/store"

export const RemoveEmptyDirectory = () => {
  const { isOpen, onOpen, onClose } = createDisclosure()
  const { pathname, isShare } = useRouter()
  const [source, setSource] = createSignal("")
  const permitted = () =>
    !isShare() &&
    objStore.state === State.Folder &&
    objStore.write &&
    userCan("delete")
  const valid = () => permitted() && pathname() === source()
  const [loading, ok] = useFetch(fsRemoveEmptyDirectory)
  const { refresh } = usePath()
  const handler = (name: string) => {
    if (name === "removeEmptyDirectory" && permitted() && !loading()) {
      setSource(pathname())
      onOpen()
    }
  }
  bus.on("tool", handler)
  onCleanup(() => {
    bus.off("tool", handler)
  })
  const t = useT()
  return (
    <Modal
      blockScrollOnMount={false}
      opened={isOpen()}
      onClose={onClose}
      size={{
        "@initial": "xs",
        "@md": "md",
      }}
    >
      <ModalOverlay />
      <ModalContent>
        <ModalHeader>{t("home.toolbar.remove_empty_directory")}</ModalHeader>
        <ModalBody>
          <p>{t("home.toolbar.remove_empty_directory-tips")}</p>
          <p style={{ "overflow-wrap": "anywhere" }}>{source()}</p>
        </ModalBody>
        <ModalFooter display="flex" gap="$2">
          <Button onClick={onClose} colorScheme="neutral">
            {t("global.cancel")}
          </Button>
          <Button
            colorScheme="danger"
            loading={loading()}
            disabled={!valid()}
            onClick={async () => {
              if (!valid() || loading()) return
              const dir = source()
              const resp = await ok(dir)
              handleResp(resp, (result) => {
                notify.success(
                  result
                    ? t("home.transfer.removed_empty", {
                        count: result.removed,
                      })
                    : resp.message,
                )
                clearChangedHistory(dir, "all")
                if (pathname() === dir) void refresh()
                onClose()
              })
            }}
          >
            {t("global.confirm")}
          </Button>
        </ModalFooter>
      </ModalContent>
    </Modal>
  )
}
