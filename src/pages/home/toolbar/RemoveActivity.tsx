import { Link } from "@solidjs/router"
import { createEffect, createSignal, onCleanup, Show, untrack } from "solid-js"
import { RemoveTaskRow, useRemoveTasks } from "~/components/RemoveTasks"
import { usePath, useRouter } from "~/hooks"
import { haveSelected, me, objStore, State, userCan } from "~/store"
import { directoryBusy } from "~/store/directory-navigation"
import { clearChangedHistory, getHistoryScope } from "~/store/history"
import { RemoveTask, UserRole } from "~/types"
import { joinBase, pathBase } from "~/utils"
import { uxText } from "~/utils/ux"

const Activity = () => {
  const { pathname } = useRouter()
  const { refresh } = usePath()
  const [last, setLast] = createSignal<RemoveTask>()
  const [changed, setChanged] = createSignal("")
  let dismiss: ReturnType<typeof setTimeout>
  onCleanup(() => clearTimeout(dismiss))
  const feed = useRemoveTasks((ended, newest) => {
    for (const { name, removal } of ended) {
      // Only single-item records include the deleted name.
      clearChangedHistory(
        removal.dir,
        removal.selected === 1 ? [pathBase(name)!] : "all",
      )
    }
    if (ended.some((task) => task.removal.dir === pathname()))
      setChanged(pathname())
    clearTimeout(dismiss)
    setLast(newest)
    if (newest?.state === 2)
      dismiss = setTimeout(() => setLast(undefined), 6000)
  })
  createEffect(() => {
    if (!changed() || directoryBusy()) return
    const here = changed() === pathname() && objStore.state === State.Folder
    setChanged("")
    if (here) untrack(() => void refresh(false, true))
  })
  const task = () => feed.active()[0] ?? last()
  return (
    <Show when={task() && objStore.state !== State.File}>
      <aside
        class="remove-activity"
        data-selection={haveSelected()}
        aria-label={uxText("删除进度", "Deletion progress", "刪除進度")}
      >
        <div class="remove-task-top">
          <Link href={joinBase("/@manage/tasks/remove")}>
            {uxText("删除任务", "Deletion tasks", "刪除任務")}
            {feed.active().length > 1 && ` (${feed.active().length})`} →
          </Link>
          <Show when={feed.offline()}>
            <span role="status">
              {uxText("正在重新连接…", "Reconnecting…", "正在重新連線…")}
            </span>
          </Show>
          <Show when={!feed.active().length}>
            <button
              type="button"
              onClick={() => setLast(undefined)}
              aria-label={uxText("关闭", "Close", "關閉")}
            >
              ×
            </button>
          </Show>
        </div>
        <RemoveTaskRow compact task={task()!} refresh={feed.refresh} />
      </aside>
    </Show>
  )
}

export const RemoveActivity = () => {
  const { isShare } = useRouter()
  return (
    <Show
      keyed
      when={
        !isShare() &&
        me().role !== UserRole.GUEST &&
        userCan("delete") &&
        getHistoryScope()
      }
    >
      {(_scope) => <Activity />}
    </Show>
  )
}
