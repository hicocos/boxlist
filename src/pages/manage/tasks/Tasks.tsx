import {
  Button,
  Checkbox,
  Flex,
  Heading,
  HStack,
  Input,
  Spacer,
  Text,
  VStack,
} from "@hope-ui/solid"
import {
  batch,
  createEffect,
  createMemo,
  createSignal,
  JSX,
  on,
  onCleanup,
  Show,
} from "solid-js"
import { Paginator } from "~/components"
import { useT } from "~/hooks"
import { Resp, TaskInfo } from "~/types"
import { handleResp, notify, r } from "~/utils"
import {
  TaskCol,
  cols,
  Task,
  TaskOrderBy,
  TaskLocal,
  isRetryable,
} from "./Task"
import { me } from "~/store"
import { uxText } from "~/utils/ux"
import "./tasks.css"

export interface TaskNameAnalyzer {
  regex: RegExp
  title: (matches: RegExpMatchArray) => string
  attrs: { [attr: string]: (matches: RegExpMatchArray) => JSX.Element }
}

export interface TasksProps {
  type: string
  done: string
  nameAnalyzer: TaskNameAnalyzer
  canRetry?: boolean
}

export interface TaskViewAttribute {
  curFetchTime: number
  prevFetchTime?: number
  prevProgress?: number
}

export interface TaskLocalContainer {
  local: TaskLocal
}

export interface TaskLocalSetter {
  setLocal: (l: TaskLocal) => void
  onChanged: () => void
}

export type TaskAttribute = TaskInfo & TaskViewAttribute & TaskLocalContainer

interface TaskPage {
  content: TaskInfo[]
  total: number
  page: number
  done_total: number
  failed: number
  succeeded: number
}

type Scope = "all" | "failed" | "succeeded"

const Tasks = (
  props: TasksProps & {
    revision?: number
    onFinish?: () => void
    onChanged: () => void
  },
) => {
  const t = useT()
  const url = `/task/${props.type}/${props.done}`
  const operateName = props.done === "undone" ? "cancel" : "delete"
  const pageSize = 20
  const [loading, setLoading] = createSignal(false)
  const [error, setError] = createSignal("")
  const [invalid, setInvalid] = createSignal(false)
  const [result, setResult] = createSignal<TaskPage>()
  const total = () => result()?.total ?? 0
  const page = () => result()?.page ?? 1
  const largeList = () => total() > pageSize * 100
  const [rows, setRows] = createSignal<(TaskInfo & TaskViewAttribute)[]>([])
  const [orderBy, setOrderBy] = createSignal<TaskOrderBy>("name")
  const [orderReverse, setOrderReverse] = createSignal(false)
  const [regexFilterValue, setRegexFilterValue] = createSignal("")
  const [showOnlyMine, setShowOnlyMine] = createSignal(false)
  const [applying, setApplying] = createSignal(false)
  // Keep selection across pages by ID. Only explicit bulk actions need
  // off-page IDs, never the task descriptions, paths or errors.
  const [selected, setSelected] = createSignal(new Map<string, boolean>())
  const [expandDefault, setExpandDefault] = createSignal(false)
  const [exceptions, setExceptions] = createSignal(new Set<string>())
  const expanded = (id: string) => expandDefault() !== exceptions().has(id)
  const allExpanded = () =>
    total() > 0 &&
    (expandDefault() ? !exceptions().size : exceptions().size === total())
  const expandAll = (value: boolean) =>
    batch(() => {
      setExpandDefault(value)
      setExceptions(new Set<string>())
    })
  const curTasks = createMemo(() =>
    rows().map((task) => ({
      ...task,
      local: { selected: selected().has(task.id), expanded: expanded(task.id) },
    })),
  )
  const getLocalSetter = (task: TaskAttribute) => (local: TaskLocal) => {
    if (local.selected !== task.local.selected) {
      const next = new Map(selected())
      if (local.selected) next.set(task.id, isRetryable(task))
      else next.delete(task.id)
      setSelected(next)
    }
    if (local.expanded !== task.local.expanded) {
      const next = new Set(exceptions())
      if (local.expanded === expandDefault()) next.delete(task.id)
      else next.add(task.id)
      setExceptions(next)
    }
  }
  const retryable = createMemo(() =>
    Array.from(selected())
      .filter(([, retry]) => retry)
      .map(([id]) => id),
  )
  const allSelected = () => selected().size > 0 && selected().size === total()
  const scopeParams = () => ({
    filter: regexFilterValue(),
    mine: showOnlyMine(),
  })
  let request: AbortController | undefined
  let doneTotal: number | undefined
  let refreshPending = false
  let filterTimer: ReturnType<typeof setTimeout> | undefined
  const refresh = async (target = page()) => {
    refreshPending = false
    clearTimeout(filterTimer)
    request?.abort()
    request = new AbortController()
    const { signal } = request
    setLoading(true)
    const resp = await r.get<never, Resp<TaskPage>>(url, {
      signal,
      timeout: 15000,
      params: {
        page: target,
        per_page: pageSize,
        order_by: orderBy(),
        reverse: orderReverse(),
        ...scopeParams(),
      },
    })
    if (signal.aborted) return
    if (resp.code !== 200) {
      setLoading(false)
      if (resp.code === 422) setInvalid(true)
      else {
        setError(resp.message)
        if (resp.code === 401) handleResp(resp)
      }
      return
    }
    const data = resp.data
    const fetchTime = Date.now()
    const previous = new Map(rows().map((task) => [task.id, task]))
    const next = data.content.map((task) => {
      const last = previous.get(task.id)
      const unchanged = task.progress === last?.progress
      return {
        ...task,
        curFetchTime: fetchTime,
        prevFetchTime: unchanged ? last?.prevFetchTime : last?.curFetchTime,
        prevProgress: unchanged ? last?.prevProgress : last?.progress,
      }
    })
    batch(() => {
      setError("")
      setInvalid(false)
      setLoading(false)
      setResult(data)
      if (!data.total) setSelected(new Map())
      setRows(next)
    })
    if (doneTotal !== undefined && doneTotal !== data.done_total)
      props.onFinish?.()
    doneTotal = data.done_total
    if (refreshPending) void refresh()
  }
  createEffect(
    on(
      () => props.revision,
      () => {
        // Continuous completions must not keep aborting a slow history page.
        if (loading()) refreshPending = true
        else void refresh()
      },
    ),
  )
  createEffect(
    on(
      [regexFilterValue, showOnlyMine],
      () => {
        request?.abort()
        clearTimeout(filterTimer)
        setInvalid(false)
        setError("")
        setResult(undefined)
        setRows([])
        setSelected(new Map())
        expandAll(false)
        setLoading(true)
        filterTimer = setTimeout(() => void refresh(1), 200)
      },
      { defer: true },
    ),
  )
  onCleanup(() => {
    clearTimeout(filterTimer)
    request?.abort()
  })
  if (props.done === "undone") {
    const interval = setInterval(() => {
      if (!loading() && !invalid() && !applying()) void refresh()
    }, 2000)
    onCleanup(() => clearInterval(interval))
  }

  const matching = async (scope: Scope) => {
    const resp = await r.get<never, Resp<Record<string, boolean>>>(url, {
      params: { page: 1, select: scope, ...scopeParams() },
    })
    if (resp.code === 200) return new Map(Object.entries(resp.data))
    handleResp(resp)
  }
  const selectAll = async (value: boolean) => {
    if (!value) {
      setSelected(new Map())
      return
    }
    setApplying(true)
    const selection = await matching("all")
    if (selection) setSelected(selection)
    setApplying(false)
  }
  const apply = async (
    action: "cancel" | "delete" | "retry",
    scope: Scope | string[],
  ) => {
    if (applying()) return
    setApplying(true)
    const ids = Array.isArray(scope)
      ? scope
      : Array.from((await matching(scope))?.keys() ?? [])
    // Limit request bodies even for very large selections.
    for (let i = 0; i < ids.length; i += 2000) {
      const resp = await r.post<never, Resp<Record<string, string>>>(
        `/task/${props.type}/${action}_some`,
        ids.slice(i, i + 2000),
      )
      handleResp(resp, (errors) => {
        const first = Object.entries(errors)[0]
        if (first) notify.error(`${first[0]}: ${first[1]}`)
      })
      if (resp.code !== 200) break
    }
    setApplying(false)
    setSelected(new Map())
    props.onChanged()
  }
  const itemProps = (col: TaskCol) => {
    return {
      fontWeight: "bold",
      fontSize: "$sm",
      color: "$neutral11",
      textAlign: col.textAlign as any,
    }
  }
  const itemPropsSort = (col: TaskCol) => {
    return {
      cursor: "pointer",
      onClick: () => {
        if (orderBy() === col.name) {
          setOrderReverse(!orderReverse())
        } else {
          batch(() => {
            setOrderBy(col.name as TaskOrderBy)
            setOrderReverse(false)
          })
        }
        void refresh(1)
      },
    }
  }
  return (
    <VStack class="task-section" w="$full" alignItems="start" spacing="$2">
      <HStack w="$full" justifyContent="space-between">
        <Heading size="lg">
          {t(`tasks.${props.done}`)} ·{" "}
          {result()?.total ?? (loading() ? "…" : "—")}
        </Heading>
        <Show when={props.done === "done"}>
          <Button
            size="sm"
            colorScheme="accent"
            loading={loading()}
            onClick={props.onChanged}
          >
            {t("global.refresh")}
          </Button>
        </Show>
      </HStack>
      <Show when={error()}>
        <Text role="alert" color="$danger10" fontSize="$sm">
          {error()}
        </Text>
      </Show>
      <Show
        when={
          total() ||
          regexFilterValue() ||
          showOnlyMine() ||
          (loading() && !result()) ||
          invalid()
        }
      >
        <HStack class="task-tools" w="$full" gap="$2" flexWrap="wrap">
          <Show when={props.done === "done"}>
            <Show when={props.canRetry}>
              <Button
                size="sm"
                disabled={applying() || !result()?.failed}
                onClick={() => apply("retry", "failed")}
              >
                {t("tasks.retry_failed")}
              </Button>
            </Show>
            <Button
              size="sm"
              colorScheme="danger"
              disabled={applying() || !total()}
              onClick={() => apply("delete", "all")}
            >
              {t("global.clear")}
            </Button>
            <Button
              size="sm"
              colorScheme="success"
              disabled={applying() || !result()?.succeeded}
              onClick={() => apply("delete", "succeeded")}
            >
              {t("tasks.clear_succeeded")}
            </Button>
          </Show>
          <Show when={props.done === "done" && props.canRetry}>
            <Button
              size="sm"
              class="task-selection"
              data-selected={selected().size}
              disabled={applying() || !retryable().length}
              onClick={() => apply("retry", retryable())}
            >
              {t("tasks.retry_selected")}
            </Button>
          </Show>
          <Button
            size="sm"
            class="task-selection"
            data-selected={selected().size}
            colorScheme="warning"
            disabled={applying() || !selected().size}
            onClick={() => apply(operateName, Array.from(selected().keys()))}
          >
            {t(`tasks.${operateName}_selected`)}
            <Show when={selected().size}> ({selected().size})</Show>
          </Button>
          <Input
            size="sm"
            flex="1 1 9rem"
            aria-label={t("tasks.filter")}
            placeholder={t(`tasks.filter`)}
            value={regexFilterValue()}
            onInput={(e) => setRegexFilterValue(e.currentTarget.value)}
            invalid={invalid()}
            disabled={applying()}
          />
          <Show when={me().role === 2}>
            <Checkbox
              disabled={applying()}
              checked={showOnlyMine()}
              onChange={(e: any) =>
                setShowOnlyMine(e.target.checked as boolean)
              }
            >
              {t(`tasks.show_only_mine`)}
            </Checkbox>
          </Show>
        </HStack>
        <Show when={invalid()}>
          <Text color="$danger10" fontSize="$sm" role="alert">
            {uxText(
              "筛选表达式有误",
              "Invalid filter expression",
              "篩選運算式有誤",
            )}
          </Text>
        </Show>
        <VStack
          class="task-list"
          data-admin={me().role === 2}
          w="$full"
          shadow="$md"
          rounded="$lg"
          spacing="$1"
          p="$1"
        >
          <div class="task-row task-header">
            <HStack class="task-name" spacing="$1">
              <Checkbox
                aria-label={uxText("全选", "Select all", "全選")}
                disabled={applying() || !total()}
                checked={allSelected()}
                indeterminate={selected().size > 0 && !allSelected()}
                onChange={(e: any) => selectAll(e.target.checked as boolean)}
              />
              <Text {...itemProps(cols[0])} {...itemPropsSort(cols[0])}>
                {t(`tasks.attr.${cols[0].name}`)}
              </Text>
            </HStack>
            <Show when={me().role === 2}>
              <Text
                class="task-creator"
                {...itemProps(cols[1])}
                {...itemPropsSort(cols[1])}
              >
                {t(`tasks.attr.${cols[1].name}`)}
              </Text>
            </Show>
            <Text
              class="task-state"
              {...itemProps(cols[2])}
              {...itemPropsSort(cols[2])}
            >
              {t(`tasks.attr.${cols[2].name}`)}
            </Text>
            <Text
              class="task-progress"
              {...itemProps(cols[3])}
              {...itemPropsSort(cols[3])}
            >
              {t(`tasks.attr.${cols[3].name}`)}
            </Text>
            <Text class="task-speed" {...itemProps(cols[4])}>
              {t(`tasks.attr.${cols[4].name}`)}
            </Text>
            <Flex class="task-actions" gap="$2">
              <Spacer />
              <Text {...itemProps(cols[5])}>
                {t(`tasks.attr.${cols[5].name}`)}
              </Text>
              <Button
                size="xs"
                colorScheme="neutral"
                onClick={() => expandAll(!allExpanded())}
                disabled={total() === 0}
              >
                {allExpanded() ? t(`tasks.fold_all`) : t(`tasks.expand_all`)}
              </Button>
            </Flex>
          </div>
          <Show when={!invalid() && !error() && !loading() && !total()}>
            <Text p="$3" fontSize="$sm" color="$neutral11">
              {uxText("暂无任务", "No tasks", "暫無任務")}
            </Text>
          </Show>
          {curTasks().map((task) => (
            <Task
              {...task}
              {...props}
              setLocal={getLocalSetter(task)}
              onChanged={() => {
                if (selected().has(task.id)) {
                  const next = new Map(selected())
                  next.delete(task.id)
                  setSelected(next)
                }
                props.onChanged()
              }}
            />
          ))}
        </VStack>
        <Paginator
          total={total()}
          current={page()}
          defaultPageSize={pageSize}
          maxShowPage={largeList() ? 0 : 4}
          pageInputLabel={
            largeList() ? uxText("页码", "Page number", "頁碼") : undefined
          }
          onChange={(p) => void refresh(p)}
        />
      </Show>
    </VStack>
  )
}

export const TypeTasks = (props: {
  type: string
  nameAnalyzer: TaskNameAnalyzer
  canRetry?: boolean
}) => {
  const t = useT()
  const [activeRevision, setActiveRevision] = createSignal(0)
  const [doneRevision, setDoneRevision] = createSignal(0)
  const refreshDone = () => setDoneRevision((n) => n + 1)
  const refreshBoth = () => {
    setActiveRevision((n) => n + 1)
    refreshDone()
  }
  return (
    <VStack w="$full" alignItems="start" spacing="$4">
      <Heading size="xl">{t(`tasks.${props.type}`)}</Heading>
      <VStack w="$full" spacing="$2">
        <Tasks
          {...props}
          done="undone"
          revision={activeRevision()}
          onFinish={refreshDone}
          onChanged={refreshBoth}
        />
        <Tasks
          {...props}
          done="done"
          revision={doneRevision()}
          onChanged={refreshBoth}
        />
      </VStack>
    </VStack>
  )
}
