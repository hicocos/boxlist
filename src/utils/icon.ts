import {
  BsFileEarmarkWordFill,
  BsFileEarmarkExcelFill,
  BsFileEarmarkPptFill,
  BsFileEarmarkPdfFill,
  BsFileEarmarkPlayFill,
  BsFileEarmarkMusicFill,
  BsFileEarmarkFontFill,
  BsFileEarmarkImageFill,
  BsFileEarmarkMinusFill,
  BsApple,
  BsWindows,
  BsFileEarmarkZipFill,
  BsMarkdownFill,
} from "solid-icons/bs"
import {
  FaSolidDatabase,
  FaSolidBook,
  FaSolidCompactDisc,
  FaSolidLink,
} from "solid-icons/fa"
import { IoFolder } from "solid-icons/io"
import { AiOutlineCloudDownload } from "solid-icons/ai"
import { AssetIcon, siteIconConfig } from "~/components/SiteIcon"
import { ImAndroid } from "solid-icons/im"
import { Obj, ObjType } from "~/types"
import { ext } from "./path"
import {
  VscodeIconsFileTypeAi2,
  VscodeIconsFileTypePhotoshop2,
} from "~/components/icons"
import { SiAsciinema } from "solid-icons/si"
import { isArchive } from "~/store/archive"
import { type IconTarget, resolveIconAsset } from "./icon-policy"
import type { IconProps, IconTypes } from "solid-icons"
import { createComponent, mergeProps } from "solid-js"

const iconMap: Record<string, IconTypes> = {
  "dmg,ipa,plist,tipa": BsApple,
  "exe,msi": BsWindows,
  apk: ImAndroid,
  db: FaSolidDatabase,
  md: BsMarkdownFill,
  epub: FaSolidBook,
  iso: FaSolidCompactDisc,
  m3u8: BsFileEarmarkPlayFill,
  "doc,docx": BsFileEarmarkWordFill,
  "xls,xlsx": BsFileEarmarkExcelFill,
  "ppt,pptx": BsFileEarmarkPptFill,
  pdf: BsFileEarmarkPdfFill,
  psd: VscodeIconsFileTypePhotoshop2,
  ai: VscodeIconsFileTypeAi2,
  url: FaSolidLink,
  cast: SiAsciinema,
}
const extensionIcons = new Map(
  Object.entries(iconMap).flatMap(([extensions, icon]) =>
    extensions.split(",").map((extension) => [extension, icon] as const),
  ),
)

// Export native glyphs for accurate manager previews and explicit defaults.
export const getDefaultIconByTypeAndName = (
  type: number,
  name: string,
  archive?: boolean,
): IconTypes => {
  if (type !== ObjType.FOLDER) {
    const icon = extensionIcons.get(ext(name).toLowerCase())
    if (icon) return icon
    if (archive ?? isArchive(name)) return BsFileEarmarkZipFill
  }
  switch (type) {
    case ObjType.FOLDER:
      return IoFolder
    case ObjType.VIDEO:
      return BsFileEarmarkPlayFill
    case ObjType.AUDIO:
      return BsFileEarmarkMusicFill
    case ObjType.TEXT:
      return BsFileEarmarkFontFill
    case ObjType.IMAGE:
      return BsFileEarmarkImageFill
    default:
      return BsFileEarmarkMinusFill
  }
}
export const getDefaultIconForTarget = (target: IconTarget): IconTypes =>
  target.id === "download"
    ? AiOutlineCloudDownload
    : getDefaultIconByTypeAndName(
        target.type,
        target.example,
        target.id === "archive" || isArchive(target.example),
      )

export const getIconByTypeAndName = (type: number, name: string): IconTypes => {
  return (props: IconProps) =>
    createComponent(
      AssetIcon,
      mergeProps(props, {
        get fallback() {
          return getDefaultIconByTypeAndName(type, name)
        },
        get asset() {
          return resolveIconAsset(siteIconConfig(), type, name, isArchive(name))
        },
      }),
    )
}
export const getIconByObj = (obj: Pick<Obj, "type" | "name">) =>
  getIconByTypeAndName(obj.type, obj.name)
