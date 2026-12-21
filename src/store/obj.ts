import naturalSort from "typescript-natural-sort"
import { cookieStorage, createStorageSignal } from "@solid-primitives/storage"
import { batch, createMemo, createSignal } from "solid-js"
import {
  changeSelection,
  emptySelectionState,
  visibleSelection,
} from "~/utils/file-selection"
import { createStore, produce } from "solid-js/store"
import { Obj, ObjType, StoreObj } from "~/types"
import { bus, log } from "~/utils"
import { keyPressed } from "./key-event"
import { local } from "./local_settings"
import { useT } from "~/hooks"

export enum State {
  Initial, // Initial state
  FetchingObj,
  FetchingObjs,
  FetchingMore,
  Folder, // Folder state
  File, // File state
  NeedPassword,
}
const initialObjStore = {
  obj: {} as Obj,
  raw_url: "",
  related: [] as Obj[],

  objs: [] as StoreObj[],
  objsPath: "",
  total: 0,

  readme: "",
  header: "",
  provider: "",
  direct_upload_tools: <string[] | undefined>undefined,
  state: State.Initial,
  err: "",
}
const [objStore, setObjStore] = createStore<
  typeof initialObjStore & {
    write?: boolean
    write_content_bypass?: boolean
  }
>(initialObjStore)

// A file preview can load its neighbours without becoming a directory.
const setSiblings = (path: string, objs: Obj[], total: number) => {
  selectionState = emptySelectionState<StoreObj>()
  setObjStore({ objsPath: path, objs, total })
}

export const ObjStore = {
  set: (data: object) => {
    setObjStore(data)
  },
  setObj: (obj: Obj) => {
    setObjStore({ obj })
  },
  setRawUrl: (raw_url: string) => {
    setObjStore("raw_url", raw_url)
  },
  setProvider: (provider: string) => {
    setObjStore("provider", provider)
  },
  setSiblings,
  setFolder: (path: string, objs: Obj[], total: number) => {
    setSiblings(path, objs, total)
    setObjStore("obj", "is_dir", true)
  },
  setReadme: (readme: string) => setObjStore("readme", readme),
  setHeader: (header: string) => setObjStore("header", header),
  setRelated: (related: Obj[]) => setObjStore("related", related),
  setWrite: (write: boolean) => setObjStore("write", write),
  setWriteContentBypass: (write_content_bypass: boolean) =>
    setObjStore("write_content_bypass", write_content_bypass),
  setState: (state: State) => setObjStore("state", state),
  setDirectUploadTools: (tools?: string[]) =>
    setObjStore("direct_upload_tools", tools),
  setErr: (err: string) => setObjStore("err", err),
}

export type OrderBy = "name" | "size" | "modified"

export const sortObjs = (orderBy: OrderBy, reverse?: boolean) => {
  log("sort:", orderBy, reverse)
  setObjStore(
    "objs",
    produce((objs) =>
      objs.sort((a, b) => {
        return (reverse ? -1 : 1) * naturalSort(a[orderBy], b[orderBy])
      }),
    ),
  )
}

export const appendObjs = (objs: Obj[]) => {
  setObjStore(
    "objs",
    produce((prev) => prev.push(...objs)),
  )
}

let selectionState = emptySelectionState<StoreObj>()
// A mounted folder owns this scope. No scope means no selectable objects.
const [selectionScope, setSelectionScope] = createSignal<{
  get: () => StoreObj[]
}>()
export const registerSelectionScope = (get: () => StoreObj[]) => {
  const scope = { get }
  setSelectionScope(scope)
  selectionState = emptySelectionState<StoreObj>()
  return () => {
    if (selectionScope() === scope) {
      setSelectionScope(undefined)
      selectionState = emptySelectionState<StoreObj>()
    }
  }
}
export const selectableObjs = createMemo(() => {
  const scope = selectionScope()
  return scope ? visibleSelection(objStore.objs, scope.get()) : []
})

export const selectedObjs = createMemo(() =>
  selectableObjs().filter((obj) => obj.selected),
)

export const hasSelectableTargets = (
  targets: readonly StoreObj[],
  names: readonly string[],
) => {
  if (!targets.length) return false
  const visible = new Set(selectableObjs())
  return targets.every((obj, i) => visible.has(obj) && obj.name === names[i])
}

const applySelection = (selected: ReadonlySet<StoreObj>) => {
  batch(() => {
    objStore.objs.forEach((obj, index) => {
      const checked = selected.has(obj)
      if (!!obj.selected !== checked)
        setObjStore("objs", index, "selected", checked)
    })
  })
}

/** Restore drag/click snapshots without interpreting a held Shift key. */
export const restoreSelectedObjs = (objects: readonly StoreObj[]) => {
  if (objects === selectedObjs()) return
  const allowed = new Set(selectableObjs())
  applySelection(new Set(objects.filter((obj) => allowed.has(obj))))
}

/** A drag event can cross many rows. Publish the entire change together. */
export const applyDragSelection = (added: StoreObj[], removed: StoreObj[]) => {
  if (!added.length && !removed.length) return
  const allowed = new Set(selectableObjs())
  const selected = new Set(selectedObjs())
  for (const obj of added) {
    if (!allowed.has(obj)) continue
    selected.add(obj)
    selectionState = { anchor: obj, baseline: null }
  }
  for (const obj of removed) {
    if (!allowed.has(obj)) continue
    selected.delete(obj)
    selectionState = emptySelectionState()
  }
  applySelection(selected)
}

export const selectObj = (
  obj: StoreObj,
  checked: boolean,
  one?: boolean,
  range = !!keyPressed["Shift"],
) => {
  const result = changeSelection(
    selectableObjs(),
    new Set(selectedObjs()),
    selectionState,
    obj,
    checked,
    { one, range: !one && range },
  )
  selectionState = result.state
  applySelection(result.selected)
}

/** Compatibility for original-store indices only; rows should pass identity. */
export const selectIndex = (
  index: number,
  checked: boolean,
  one?: boolean,
  range?: boolean,
) => {
  if (!Number.isInteger(index) || index < 0 || !objStore.objs[index]) return
  selectObj(objStore.objs[index], checked, one, range)
}

export const selectAll = (checked: boolean) => {
  selectionState = emptySelectionState<StoreObj>()
  applySelection(new Set(checked ? selectableObjs() : []))
}

export const allChecked = () => {
  return selectedNum() > 0 && selectedNum() === selectableObjs().length
}

export const oneChecked = () => {
  return selectedNum() === 1
}

export const haveSelected = () => {
  return selectedNum() > 0
}

export const isIndeterminate = () => {
  return selectedNum() > 0 && selectedNum() < selectableObjs().length
}

const selectedNum = createMemo(() => selectedObjs().length)

export type LayoutType = "list" | "grid" | "image"
const [pathname, setPathname] = createSignal<string>(location.pathname)
const layoutRecord: Record<string, LayoutType> = (() => {
  try {
    return JSON.parse(localStorage.getItem("layoutRecord") || "{}")
  } catch (e) {
    return {}
  }
})()

bus.on("pathname", (p) => setPathname(p))
const [_layout, _setLayout] = createSignal<LayoutType>(
  layoutRecord[pathname()] || local["global_default_layout"],
)
export const layout = () => {
  const layout = layoutRecord[pathname()]
  _setLayout(layout || local["global_default_layout"])
  return _layout()
}
export const setLayout = (layout: LayoutType) => {
  layoutRecord[pathname()] = layout
  localStorage.setItem("layoutRecord", JSON.stringify(layoutRecord))
  _setLayout(layout)
}

const [_checkboxOpen, setCheckboxOpen] = createStorageSignal<string>(
  "checkbox-open",
  "false",
)
export const checkboxOpen = () => _checkboxOpen() === "true"

export const toggleCheckbox = () => {
  setCheckboxOpen(checkboxOpen() ? "false" : "true")
}

export { objStore }
// Share codes belong to a single share in this tab. Never put a directory
// password or the previous share's code in a public download link.
const [password, updatePassword] = createSignal(
  cookieStorage.getItem("browser-password") || "",
)
let shareKey = ""
export { password }
export const selectPasswordScope = (share: string) => {
  const key = share ? "share-code:" + share : ""
  if (key === shareKey) return
  shareKey = key
  updatePassword(
    (key
      ? sessionStorage.getItem(key)
      : cookieStorage.getItem("browser-password")) || "",
  )
}
export const setPassword = (value: string) => {
  updatePassword(value)
  if (shareKey) sessionStorage.setItem(shareKey, value)
  else cookieStorage.setItem("browser-password", value)
}

const getCountStr = (
  objs: StoreObj[],
  prefix: string,
  filterType?: ObjType,
) => {
  const t = useT()

  if (filterType) {
    objs = objs.filter((obj) => obj.is_dir || obj.type === filterType)
  }

  if (objs.length === 0) return ""

  const folders = objs.filter((o) => o.is_dir).length
  const files = objs.length - folders
  const vars = { folders: folders.toString(), files: files.toString() }
  const key =
    folders && files
      ? `${prefix}`
      : folders
        ? `${prefix}_folders`
        : files
          ? `${prefix}_files`
          : ""
  return key ? t(`home.obj.count.${key}`, vars) : ""
}

export const countMsg = (filterType?: ObjType) =>
  getCountStr(selectableObjs(), "count", filterType)

export const selectedMsg = (filterType?: ObjType) => {
  const selectedList = selectedObjs()
  const isSelected = selectedList.length > 0

  return isSelected ? getCountStr(selectedList, "selected", filterType) : ""
}

export const smartCountMsg = (filterType?: ObjType) => {
  const selectedList = selectedObjs()
  const isSelected = selectedList.length > 0

  return isSelected
    ? getCountStr(selectedList, "selected", filterType)
    : countMsg(filterType)
}

export const [uploadConfig, setUploadConfig] = createStore({
  asTask: false,
  overwrite: false,
  rapid: true,
})

export const [shouldKeepState, setShouldKeepState] = createSignal(false)
