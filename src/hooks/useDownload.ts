import axios, { type CancelToken } from "axios"
import { getSettingBool, local, me, password, selectedObjs } from "~/store"
import { bus, fsList, notify, pathBase, pathDir, pathJoin } from "~/utils"
import { getLinkByDirAndObj, useRouter, useSelectedLink, useT } from "~/hooks"
import { Obj, UserMethods } from "~/types"
import type { ZipEntry } from "~/utils/zip-stream"

export const canPackageDownload = () =>
  UserMethods.is_admin(me()) || getSettingBool("package_download")

export interface DownloadEntry extends ZipEntry {
  url: string
}

// Keep paths relative to the selected directory for both ZIP and Aria2.
export async function collectDownloads(
  selected: readonly Obj[],
  root: string,
  share: boolean,
  token?: CancelToken,
  onFolder?: (path: string) => void,
) {
  const pwd = password()
  const entries: DownloadEntry[] = []
  const seen = new Set<string>()
  const walk = async (objects: readonly Obj[], parent: string) => {
    for (const obj of objects) {
      token?.throwIfRequested()
      const name = parent ? pathJoin(parent, obj.name) : obj.name
      if (
        !obj.name ||
        obj.name === "." ||
        obj.name === ".." ||
        /[\/\\\0]/.test(obj.name) ||
        seen.has(name)
      )
        throw new Error(`Invalid or duplicate path: ${name}`)
      seen.add(name)
      entries.push({
        name,
        size: obj.size,
        modified: obj.modified,
        directory: obj.is_dir,
        url: obj.is_dir
          ? ""
          : getLinkByDirAndObj(
              pathJoin(root, parent),
              obj,
              "direct",
              share,
              true,
              pwd,
            ),
      })
      if (obj.is_dir) {
        onFolder?.(name)
        const resp = await fsList(pathJoin(root, name), pwd, 1, 0, false, token)
        if (resp.code !== 200) throw new Error(`${name} · ${resp.message}`)
        await walk(resp.data.content ?? [], name)
      }
    }
  }
  await walk(selected, "")
  return entries
}

export const useDownload = () => {
  const { rawLinks } = useSelectedLink()
  const t = useT()
  const { pathname, isShare } = useRouter()
  const files = async (selected: Obj[]) => {
    if (selected.some((obj) => obj.is_dir))
      notify.info(t("home.package_download.fetching_struct"))
    const items = await collectDownloads(selected, pathname(), isShare())
    const result = items.filter((item) => !item.directory)
    if (!result.length) notify.warning(t("home.package_download.empty"))
    return result
  }
  return {
    batchDownloadSelected: () => {
      if (selectedObjs().some((obj) => obj.is_dir)) {
        if (canPackageDownload()) {
          bus.emit("tool", "package_download")
          return
        }
        notify.warning(t("home.toolbar.package_download_disabled"))
      }
      rawLinks(true).forEach((url) => window.open(url, "_blank"))
    },
    sendToAria2: async () => {
      const { aria2_rpc_url, aria2_rpc_secret } = local
      if (!aria2_rpc_url) {
        notify.warning(t("home.toolbar.aria2_not_set"))
        return
      }
      const rpc = async (method: string, ...params: unknown[]) => {
        if (aria2_rpc_secret) params.unshift("token:" + aria2_rpc_secret)
        const { data } = await axios.post(aria2_rpc_url, {
          id: Math.random().toString(),
          jsonrpc: "2.0",
          method,
          params,
        })
        if (data.error) throw new Error(data.error.message)
        return data.result
      }
      let sent = 0
      let total = 0
      try {
        const items = await files(selectedObjs())
        if (!items.length) return
        total = items.length
        const options = await rpc("aria2.getGlobalOption")
        const base = options.dir.replace(/\/$/, "")
        for (const { name, url } of items) {
          const parent = pathDir(name)
          const gid = await rpc("aria2.addUri", [url], {
            out: pathBase(name),
            dir: parent ? `${base}/${parent}` : base || "/",
          })
          if (!gid) throw new Error(name)
          sent++
        }
        notify.success(t("home.toolbar.send_aria2_success"))
      } catch (error) {
        const message = axios.isAxiosError(error)
          ? error.response?.data?.error?.message || error.message
          : String(error)
        const status = total
          ? `Aria2 (${sent}/${total})`
          : t("home.package_download.fetching_struct_failed")
        notify.error(`${status} · ${message}`)
      }
    },
    playlistDownloadSelected: async () => {
      const selected = selectedObjs()
      const saveName =
        (selected.length === 1 ? selected[0].name : pathBase(pathname())) ||
        t("manage.sidemenu.home")
      try {
        const items = await files(selected)
        if (!items.length) return
        const lines = items.map(
          ({ name, url }) =>
            `#EXTINF:-1,${pathBase(name)?.replace(/[\r\n]/g, " ")}\n${url}\n`,
        )
        const a = document.createElement("a")
        a.href = URL.createObjectURL(
          new Blob(["#EXTM3U\n", ...lines], {
            type: "application/x-mpegURL",
          }),
        )
        a.download = `${saveName}.m3u8`
        a.click()
        URL.revokeObjectURL(a.href)
      } catch (error) {
        notify.error(
          `${t("home.package_download.fetching_struct_failed")} · ${error}`,
        )
      }
    },
  }
}
