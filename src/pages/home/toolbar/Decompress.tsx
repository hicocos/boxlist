import {
  Checkbox,
  createDisclosure,
  HStack,
  Input,
  Text,
  VStack,
} from "@hope-ui/solid"
import { useFetch, usePath, useRouter, useT } from "~/hooks"
import { bus, fsArchiveDecompress, handleResp, notify } from "~/utils"
import { batch, createSignal, onCleanup } from "solid-js"
import { ModalFolderChoose } from "~/components"
import { clearChangedHistory, objStore, selectedObjs, userCan } from "~/store"
import { uxText } from "~/utils/ux"
import { CreateFolderButton, notifyTransferQueued } from "./CopyMove"
import { canUseSelectionAction } from "./operations"

export const Decompress = () => {
  const t = useT()
  const { isOpen, onOpen, onClose } = createDisclosure()
  const [loading, ok] = useFetch(fsArchiveDecompress)
  const { pathname, isShare } = useRouter()
  const { refresh } = usePath()
  const [innerPath, setInnerPath] = createSignal("")
  const [archivePass, setArchivePass] = createSignal("")
  const [cacheFull, setCacheFull] = createSignal(true)
  const [putIntoNewDir, setPutIntoNewDir] = createSignal(false)
  const [overwrite, setOverwrite] = createSignal(false)
  const [srcPath, setSrcPath] = createSignal("")
  const [srcName, setSrcName] = createSignal<string[]>([])
  const handler = (name: string) => {
    if (
      name === "decompress" &&
      !isShare() &&
      canUseSelectionAction("decompress")
    ) {
      const path = pathname()
      batch(() => {
        setSrcPath(path)
        setSrcName(selectedObjs().map((o) => o.name))
        setOverwrite(false)
        setPutIntoNewDir(false)
        setCacheFull(true)
        setInnerPath("/")
        setArchivePass("")
      })
      onOpen()
    }
  }
  const extractHandler = (args: string) => {
    if (isShare() || !userCan("decompress")) return
    const { inner, pass } = JSON.parse(args)
    const path = pathname()
    const idx = path.lastIndexOf("/")
    batch(() => {
      setSrcPath(path.slice(0, idx))
      setSrcName([path.slice(idx + 1)])
      setOverwrite(false)
      setPutIntoNewDir(false)
      setCacheFull(false)
      setInnerPath(inner)
      setArchivePass(pass)
    })
    onOpen()
  }
  bus.on("tool", handler)
  bus.on("extract", extractHandler)
  onCleanup(() => {
    bus.off("tool", handler)
    bus.off("extract", extractHandler)
  })
  const header = () => {
    if (innerPath() === "/") {
      return t("home.toolbar.choose_dst_folder")
    }
    return t("home.toolbar.archive.extract_header", { path: innerPath() })
  }
  return (
    <ModalFolderChoose
      header={header()}
      opened={isOpen()}
      onClose={onClose}
      loading={loading()}
      defaultValue={srcPath}
      validate={(dst) => {
        if (dst === pathname() && !objStore.write)
          return uxText(
            "当前目录只读，请选择可写的目标目录。",
            "This folder is read-only. Choose a writable destination.",
            "目前的目錄唯讀，請選擇可寫入的目標目錄。",
          )
      }}
      headerSlot={(handler) => <CreateFolderButton handler={handler} />}
      footerSlot={
        <VStack w="$full" spacing="$2">
          <Checkbox
            mr="auto"
            checked={overwrite()}
            onChange={() => setOverwrite(!overwrite())}
          >
            {t("home.conflict_policy.overwrite_existing")}
          </Checkbox>
        </VStack>
      }
      onSubmit={async (dst) => {
        if (loading() || !srcName().length || !userCan("decompress")) return
        const resp = await ok(
          srcPath(),
          dst,
          srcName(),
          archivePass(),
          innerPath(),
          cacheFull(),
          putIntoNewDir(),
          overwrite(),
        )
        handleResp(resp, (result) => {
          clearChangedHistory(dst, "all")
          if (pathname() === dst) void refresh()
          onClose()
          if (result?.task?.length) notifyTransferQueued("decompress")
          else notify.success(resp.message)
        })
      }}
    >
      <VStack spacing="$1" alignItems="flex-start">
        <HStack width="100%" spacing="$1">
          <Text size="sm" css={{ whiteSpace: "nowrap" }}>
            {t(`home.toolbar.decompress-pass`)}
          </Text>
          <Input
            type="password"
            aria-label={t("home.toolbar.decompress-pass")}
            value={archivePass()}
            onInput={(e: any) => setArchivePass(e.target.value as string)}
            size="sm"
            flexGrow="1"
          />
        </HStack>
        <Checkbox
          checked={cacheFull()}
          onChange={(e: any) => setCacheFull(e.target.checked as boolean)}
        >
          {t(`home.toolbar.decompress-cache-full`)}
        </Checkbox>
        <Checkbox
          checked={putIntoNewDir()}
          onChange={(e: any) => setPutIntoNewDir(e.target.checked as boolean)}
        >
          {t(`home.toolbar.decompress-put-into-new`)}
        </Checkbox>
        <div />
      </VStack>
    </ModalFolderChoose>
  )
}
