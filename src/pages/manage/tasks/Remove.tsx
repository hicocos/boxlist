import { Button, Heading } from "@hope-ui/solid"
import { createSignal, Index, Show } from "solid-js"
import { RemoveTaskRow, useRemoveTasks } from "~/components/RemoveTasks"
import { useManageTitle, useT } from "~/hooks"
import { uxText } from "~/utils/ux"

const Remove = () => {
  useManageTitle("manage.sidemenu.remove")
  const t = useT()
  const feed = useRemoveTasks()
  const [limit, setLimit] = createSignal(20)
  return (
    <section class="remove-history">
      <div class="remove-task-top">
        <Heading size="xl">
          {uxText("删除任务", "Deletion tasks", "刪除任務")}
        </Heading>
        <Button size="sm" colorScheme="neutral" onClick={() => feed.refresh()}>
          {t("global.refresh")}
        </Button>
      </div>
      <p>
        {uxText(
          "关闭网页后，服务器会继续删除。取消只能停止后续操作，已删除的内容不会恢复。",
          "Deletion continues after you close the page. Canceling stops further work and cannot undo completed deletions.",
          "關閉網頁後，伺服器會繼續刪除。取消只能停止後續操作，已刪除的內容不會恢復。",
        )}
      </p>
      <Show when={feed.offline()}>
        <p role="status">
          {uxText(
            "暂时无法获取进度，正在重新连接…",
            "Progress unavailable. Reconnecting…",
            "暫時無法取得進度，正在重新連線…",
          )}
        </p>
      </Show>
      <Show when={feed.loading() && !feed.offline()}>
        {uxText("加载中…", "Loading…", "載入中…")}
      </Show>
      <Show when={feed.active().length}>
        <Heading size="lg">
          {t("tasks.undone")} · {feed.active().length}
        </Heading>
        <Index each={feed.active()}>
          {(task) => <RemoveTaskRow task={task()} refresh={feed.refresh} />}
        </Index>
      </Show>
      <Show when={!feed.loading()}>
        <Heading size="lg">{uxText("删除记录", "History", "刪除紀錄")}</Heading>
        <Index
          each={feed.done().slice(0, limit())}
          fallback={
            <p>
              {uxText("暂无删除记录", "No deletion history", "暫無刪除紀錄")}
            </p>
          }
        >
          {(task) => <RemoveTaskRow task={task()} refresh={feed.refresh} />}
        </Index>
        <Show when={feed.done().length > limit()}>
          <Button
            size="sm"
            colorScheme="neutral"
            onClick={() => setLimit((n) => n + 20)}
          >
            {uxText("显示更多", "Show more", "顯示更多")}
          </Button>
        </Show>
      </Show>
    </section>
  )
}
export default Remove
