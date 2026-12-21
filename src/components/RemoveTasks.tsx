import { Button } from "@hope-ui/solid"
import { createSignal, onCleanup, onMount, Show } from "solid-js"
import { useT } from "~/hooks"
import { me } from "~/store"
import { type RemoveTask, type Resp, UserRole } from "~/types"
import { bus, handleResp, r } from "~/utils"
import { uxText } from "~/utils/ux"
import "./remove-tasks.css"

const finished = (task: RemoveTask) => [2, 4, 7].includes(task.state)
const timestamp = (task: RemoveTask) =>
  new Date(task.end_time ?? task.start_time ?? 0).getTime()
const latest = (a: RemoveTask, b: RemoveTask) => timestamp(b) - timestamp(a)

// Poll only for observation. The server owns the queue and all delete requests.
export const useRemoveTasks = (
  onFinish?: (ended: RemoveTask[], newest?: RemoveTask) => void,
) => {
  const [active, setActive] = createSignal<RemoveTask[]>([])
  const [done, setDone] = createSignal<RemoveTask[]>([])
  const [offline, setOffline] = createSignal(false)
  const [loading, setLoading] = createSignal(true)
  let timer: ReturnType<typeof setTimeout> | undefined
  let request: AbortController | undefined
  const refresh = async (history = true) => {
    clearTimeout(timer)
    request?.abort()
    request = new AbortController()
    const { signal } = request
    const list = (kind: string): Promise<Resp<RemoveTask[]>> =>
      r.get(`/task/remove/${kind}`, { signal, timeout: 10000 })
    const reconnect = () => {
      setOffline(true)
      timer = setTimeout(() => refresh(history), 3500)
    }
    const response = await list("undone")
    if (signal.aborted) return
    if (response.code !== 200) return reconnect()
    const running = (response.data ?? []).filter(
      (task) =>
        !finished(task) &&
        (!onFinish ||
          me().role !== UserRole.ADMIN ||
          task.creator === me().username),
    )
    const remaining = new Set(running.map((task) => task.id))
    const ended = active().filter((task) => !remaining.has(task.id))
    if (ended.length > 0 || (history && !onFinish)) {
      const result = await list("done")
      if (signal.aborted) return
      if (result.code !== 200) return reconnect()
      const records = (result.data ?? []).sort(latest)
      if (onFinish) {
        const ids = new Set(ended.map((task) => task.id))
        // A record may already have been cleared from history. Its directory
        // still needs refreshing, once per poll even if several tasks ended.
        onFinish(
          ended,
          records.find((task) => ids.has(task.id)),
        )
      } else setDone(records)
    }
    setActive(running.sort(latest))
    setOffline(false)
    setLoading(false)
    if (running.length || !onFinish)
      timer = setTimeout(() => refresh(false), running.length ? 1200 : 5000)
  }
  const submitted = (task: RemoveTask) => {
    setActive((prev) => [task, ...prev.filter((t) => t.id !== task.id)])
    void refresh(false)
  }
  const resume = () => {
    if (!document.hidden) void refresh()
  }
  onMount(() => {
    bus.on("removal", submitted)
    window.addEventListener("online", resume)
    document.addEventListener("visibilitychange", resume)
    void refresh()
  })
  onCleanup(() => {
    request?.abort()
    clearTimeout(timer)
    bus.off("removal", submitted)
    window.removeEventListener("online", resume)
    document.removeEventListener("visibilitychange", resume)
  })
  return { active, done, offline, loading, refresh }
}

export const RemoveTaskRow = (props: {
  task: RemoveTask
  refresh: () => void
  compact?: boolean
}) => {
  const t = useT()
  const [busy, setBusy] = createSignal(false)
  const details = () => props.task.removal
  const scanning = () => details().scanning && props.task.state === 1
  const status = () => {
    if (scanning()) return uxText("正在扫描", "Scanning", "正在掃描")
    if (props.task.state === 1 && details().throttled)
      return uxText("降速删除", "Slowed down", "降速刪除")
    if (props.task.state === 1)
      return uxText("正在删除", "Deleting", "正在刪除")
    if (props.task.state === 7 && details().deleted > 0)
      return uxText("部分失败", "Partial failure", "部分失敗")
    return t(`tasks.state.${props.task.state}`)
  }
  const count = () => {
    const { total, deleted, objects, scanning, selected } = details()
    const unit = objects
      ? uxText("个对象", "objects", "個物件")
      : uxText("项", "items", "項")
    if (scanning)
      return uxText(
        `已扫描 ${total.toLocaleString()} 个对象`,
        `${total.toLocaleString()} objects scanned`,
        `已掃描 ${total.toLocaleString()} 個物件`,
      )
    if (!total && !finished(props.task))
      return uxText(
        `已选 ${selected} 项`,
        `${selected} selected`,
        `已選 ${selected} 項`,
      )
    const pair = `${deleted.toLocaleString()} / ${total.toLocaleString()} ${unit}`
    return uxText(`已删除 ${pair}`, `Deleted ${pair}`, `已刪除 ${pair}`)
  }
  const failureCount = () => {
    const { failed, deleted, total } = details()
    const n = failed.toLocaleString()
    const count = uxText(`失败 ${n} 项`, `${n} failed`, `失敗 ${n} 項`)
    if (deleted + failed !== total) return count
    const percent = (100 * failed) / total
    const rate = percent < 0.01 ? "<0.01%" : `${percent.toFixed(2)}%`
    return count + uxText(`，失败率 ${rate}`, ` (${rate})`, `，失敗率 ${rate}`)
  }
  const action = async () => {
    if (busy()) return
    setBusy(true)
    const endpoint = finished(props.task) ? "delete" : "cancel"
    const resp = await r.post<never, Resp<unknown>>(
      `/task/remove/${endpoint}?tid=${encodeURIComponent(props.task.id)}`,
    )
    setBusy(false)
    handleResp(resp, () => props.refresh())
  }
  const failure = () => {
    if (props.task.error.startsWith("SlowDown:"))
      return uxText(
        "存储服务限制了请求速度（503 SlowDown）。请刷新目录后重新选择剩余内容。",
        "The storage service rate-limited the requests (503 SlowDown). Refresh and select the remaining items.",
        "儲存服務限制了請求速度（503 SlowDown）。請重新整理目錄後重新選取剩餘內容。",
      )
    if (props.task.error.startsWith("Server restarted during deletion."))
      return uxText(
        "服务器重启，删除已中断。请刷新目录后重新选择剩余内容。",
        props.task.error,
        "伺服器重啟，刪除已中斷。請重新整理目錄後重新選取剩餘內容。",
      )
    return props.task.error
  }
  const known = () =>
    !details().scanning && (details().total > 0 || props.task.state === 2)
  const percent = () =>
    props.task.progress === 100
      ? 100
      : Math.min(99.99, Number(props.task.progress.toFixed(2)))
  return (
    <article class="remove-task" data-state={props.task.state}>
      <div class="remove-task-top">
        <strong title={props.task.name}>
          {props.task.name}
          <Show when={details().selected > 1}>
            {" · "}
            {details().selected} {uxText("项", "items", "項")}
          </Show>
        </strong>
        <span class="remove-task-state">{status()}</span>
        <Show when={known()}>
          <b>{percent()}%</b>
        </Show>
      </div>
      <Show
        when={known()}
        fallback={!finished(props.task) && <progress aria-label={status()} />}
      >
        <progress max="100" value={props.task.progress} aria-label={status()} />
      </Show>
      <div class="remove-task-bottom">
        <div>
          <div>{count()}</div>
          <Show when={details().failed > 0}>
            <div class="remove-task-failed">{failureCount()}</div>
          </Show>
          <Show when={details().retries > 0}>
            <div class="remove-task-meta">
              {details().throttled &&
                uxText("存储限流，", "Rate limited, ", "儲存限流，")}
              {uxText(
                `自动重试 ${details().retries} 次`,
                `${details().retries} automatic retries`,
                `自動重試 ${details().retries} 次`,
              )}
            </div>
          </Show>
          <Show
            when={
              details().selected > 1 &&
              details().current &&
              !finished(props.task)
            }
          >
            <div class="remove-task-current" title={details().current}>
              {details().current}
            </div>
          </Show>
          <Show when={!props.compact}>
            <div class="remove-task-meta">
              {props.task.creator} ·{" "}
              {props.task.start_time &&
                new Date(props.task.start_time).toLocaleString()}
              <Show when={props.task.start_time && props.task.end_time}>
                {" · "}
                {(
                  (Date.parse(props.task.end_time!) -
                    Date.parse(props.task.start_time!)) /
                  1000
                ).toFixed(1)}{" "}
                s
              </Show>
            </div>
          </Show>
        </div>
        <Show when={!props.compact || !finished(props.task)}>
          <Button
            size="sm"
            colorScheme="neutral"
            onClick={action}
            loading={busy()}
            disabled={props.task.state === 3}
          >
            {finished(props.task)
              ? uxText("移除记录", "Remove record", "移除紀錄")
              : uxText("取消删除", "Cancel deletion", "取消刪除")}
          </Button>
        </Show>
      </div>
      <Show when={props.task.error && props.task.state === 7}>
        <p role="alert">{failure()}</p>
      </Show>
    </article>
  )
}
