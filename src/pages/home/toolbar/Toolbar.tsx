import { Portal } from "solid-js/web"
import { Center } from "./Center"
import { Right } from "./Right"
import { Copy, Move } from "./CopyMove"
import { Delete } from "./Delete"
import { RemoveActivity } from "./RemoveActivity"
import { Rename } from "./Rename"
import { NewFile } from "./NewFile"
import { Mkdir } from "./Mkdir"
import { RecursiveMove } from "./RecursiveMove"
import { RemoveEmptyDirectory } from "./RemoveEmptyDirectory"
import { BatchRename } from "./BatchRename"
import { OfflineDownloadEnhanced } from "./OfflineDownloadEnhanced"
import { PackageDownloadModal } from "./Download"
import { createMemo, lazy, Show } from "solid-js"
import { useRouter } from "~/hooks"
import { getHistoryScope } from "~/store/history"
import { ModalWrapper } from "./ModalWrapper"
import { LocalSettings } from "./LocalSettings"
import { BackTop } from "./BackTop"
import { Decompress } from "./Decompress"
import { Share } from "./Share"
import { GenerateDerivatives } from "./GenerateDerivatives"

const Upload = lazy(() => import("../uploads/Upload"))

export const Modal = () => {
  const { pathname, searchParams } = useRouter()
  // An open file operation belongs to the account and listing that opened it.
  const actionScope = createMemo(() =>
    JSON.stringify([getHistoryScope(), pathname(), searchParams.page]),
  )
  return (
    <>
      <Show when={actionScope()} keyed>
        {(_scope) => (
          <>
            <Copy />
            <Move />
            <Rename />
            <Delete />
            <Decompress />
            <NewFile />
            <Mkdir />
            <Share />
            <RecursiveMove />
            <RemoveEmptyDirectory />
            <BatchRename />
            <PackageDownloadModal />
          </>
        )}
      </Show>
      <GenerateDerivatives />
      <OfflineDownloadEnhanced />
      <ModalWrapper name="upload" title="home.toolbar.upload">
        <Upload />
      </ModalWrapper>
      <LocalSettings />
    </>
  )
}

export const Toolbar = () => {
  return (
    <Portal>
      <Right />
      <Center />
      <RemoveActivity />
      <Modal />
      <BackTop />
    </Portal>
  )
}
