import { IconTypes } from "solid-icons"
import { TiDeleteOutline } from "solid-icons/ti"
import { CgRename, CgShare } from "solid-icons/cg"
import { TbArchive, TbFileArrowRight } from "solid-icons/tb"
import { TbCopy, TbLink } from "solid-icons/tb"
import { AiTwotoneDelete } from "solid-icons/ai"
import { CgFileAdd, CgFolderAdd, CgFolderRemove } from "solid-icons/cg"
import { SiteDownloadIcon } from "~/components/SiteIcon"
import { ImMoveUp } from "solid-icons/im"
import { BiRegularRename } from "solid-icons/bi"
import { FaSolidMagnet } from "solid-icons/fa"
import { FiExternalLink } from "solid-icons/fi"
import { isArchive, objStore, selectedObjs, userCan } from "~/store"

export function canUseSelectionAction(
  action: "rename" | "move" | "copy" | "delete" | "decompress",
) {
  if (!userCan(action)) return false
  // Copying and extracting write to a separately chosen destination.
  if (action === "copy") return true
  if (action === "decompress") {
    const items = selectedObjs()
    return (
      items.length > 0 &&
      items.every((obj) => !obj.is_dir && isArchive(obj.name))
    )
  }
  return !!objStore.write
}

export interface Operations {
  [key: string]: {
    icon: IconTypes
    color?: string
    p?: boolean
  }
}
export const operations: Operations = {
  open_with: { icon: FiExternalLink, color: "$info9" },
  rename: { icon: CgRename, color: "$accent9" },
  copy: { icon: TbCopy, color: "$success9" },
  move: { icon: TbFileArrowRight, color: "$warning9" },
  delete: { icon: AiTwotoneDelete, color: "$danger9" },
  decompress: { icon: TbArchive, color: "$neutral9" },
  copy_link: { icon: TbLink, color: "$info9" },
  mkdir: { icon: CgFolderAdd, p: true },
  recursive_move: { icon: ImMoveUp, p: true },
  remove_empty_directory: { icon: CgFolderRemove, p: true },
  batch_rename: { icon: BiRegularRename, p: true },
  new_file: { icon: CgFileAdd, p: true },
  cancel_select: { icon: TiDeleteOutline },
  download: { icon: SiteDownloadIcon, color: "$primary9" },
  share: { icon: CgShare, color: "$primary9" },
  offline_download_torrent: { icon: FaSolidMagnet, color: "$accent9" },
}
// interface Operation {
//   label: string;
//   icon: IconTypes;
//   color?: string;
// }
// const operations: Operation[] = [
//   { label: "rename", icon: CgRename },
//   { label: "move", icon: OcFilemoved2 },
//   { label: "copy", icon: TbCopy },
//   { label: "delete", icon: AiOutlineDelete },
//   { label: "copy_url", icon: FiLink },
//   { label: "new_file", icon: CgFileAdd },
//   { label: "mkdir", icon: CgFolderAdd },
// ];
