import { createEffect, onCleanup } from "solid-js"
import { getSetting } from "~/store"
import { pathBase } from "~/utils"
import { useRouter } from "./useRouter"
import { useT } from "./useT"

// A nested preview owns the tab title until it closes. Keep the parent
// title up to date even when a preview temporarily covers it.
const titles: { text: string }[] = []

const useTitle = (title: string | (() => string)) => {
  const entry = { text: document.title }
  titles.push(entry)
  const update = (text: string) => {
    entry.text = text
    if (titles.at(-1) === entry) document.title = text
  }
  if (typeof title === "function") {
    createEffect(() => update(title()))
  } else {
    update(title)
  }
  onCleanup(() => {
    titles.splice(titles.indexOf(entry), 1)
    const active = titles.at(-1)
    if (active) document.title = active.text
  })
}

export const useObjTitle = () => {
  const t = useT()
  const { pathname } = useRouter()
  useTitle(
    () =>
      `${
        pathname() === "/" ? t("manage.sidemenu.home") : pathBase(pathname())
      } | ${getSetting("site_title")}`,
  )
}

export const useManageTitle = (title: string) => {
  const t = useT()
  useTitle(() => `${t(title)} | ${t("manage.title")}`)
}

export { useTitle }
