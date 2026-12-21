import {
  ExtractFolder,
  OrderBy,
  OrderDirection,
  Share,
  ShareInfo,
} from "~/types"
import { base_path } from "."

export const newShare = (files: string[] = []): Share => ({
  id: undefined,
  files,
  disabled: false,
  expires: null,
  pwd: "",
  max_accessed: 0,
  order_by: OrderBy.None,
  order_direction: OrderDirection.None,
  extract_folder: ExtractFolder.None,
  remark: "",
  readme: "",
  header: "",
})

const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

export const randomPwd = () => {
  const arr: string[] = Array.from(
    { length: 5 },
    () => letters[Math.floor(Math.random() * letters.length)],
  )
  return arr.join("")
}

export const makeTemplateData = (
  share: ShareInfo,
  other?: { [k: string]: any },
) => {
  return {
    base_url: location.origin + base_path,
    ...share,
    ...other,
  }
}
