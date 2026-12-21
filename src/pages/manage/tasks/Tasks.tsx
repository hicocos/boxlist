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
  TaskStateEnum,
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

const undoneStatePriority: Record<number, number> = {
  1: 0,
  0: 1,
  8: 1,
  9: 1,
  3: 2,
  5: 2,
  6: 2,
}

const Tasks = (
  props: TasksProps & {
    revision?: number
    onFinish?: () => void
    onChanged: () => void
  },
) => {
  const t = useT()
  const [loading, setLoading] = createSignal(false)
  let request: AbortController | undefined
  const [tasks, setTasks] = createSignal<TaskAttribute[]>([])
  const [orderBy, setOrderBy] = createSignal<TaskOrderBy>("name")
  const [orderReverse, setOrderReverse] = createSignal(false)
  const sorter: Record<TaskOrderBy, (a: TaskInfo, b: TaskInfo) => number> = {
    name: (a, b) => a.name.localeCompare(b.name),
    creator: (a, b) => a.creator.localeCompare(b.creator),
    state: (a, b) => a.state - b.state,
    progress: (a, b) => b.progress - a.progress,
  }
  const curSorter = createMemo(() => {
    return (a: TaskInfo, b: TaskInfo) => {
      if (props.done === "undone" && orderBy() === "name" && !orderReverse()) {
        const priorityDelta =
          (undoneStatePriority[a.state] ?? 3) -
          (undoneStatePriority[b.state] ?? 3)
        if (priorityDelta !== 0) {
          return priorityDelta
        }
      }
      return (
        (orderReverse() ? -1 : 1) *
        (sorter[orderBy()](a, b) || a.id.localeCompare(b.id))
      )
    }
  })
  const refresh = async () => {
    request?.abort()
    request = new AbortController()
    const { signal } = request
    setLoading(true)
    const resp = await r.get<never, Resp<TaskInfo[]>>(
      `/task/${props.type}/${props.done}`,
      { signal, timeout: 15000 },
    )
    if (signal.aborted) return
    setLoading(false)
    handleResp(resp, (data) => {
      const fetchTime = Date.now()
      const previous = new Map(tasks().map((task) => [task.id, task]))
      const next = (data ?? []).map((task) => {
        const last = previous.get(task.id)
        previous.delete(task.id)
        const unchanged = task.progress === last?.progress
        return {
          ...task,
          curFetchTime: fetchTime,
          prevFetchTime: unchanged ? last?.prevFetchTime : last?.curFetchTime,
          prevProgress: unchanged ? last?.prevProgress : last?.progress,
          local: last?.local ?? { selected: false, expanded: false },
        }
      })
      setTasks(next)
      if (previous.size) props.onFinish?.()
    })
  }
  createEffect(
    on(
      () => props.revision,
      () => void refresh(),
    ),
  )
  onCleanup(() => request?.abort())
  if (props.done === "undone") {
    const interval = setInterval(() => {
      if (!loading()) void refresh()
    }, 2000)
    onCleanup(() => clearInterval(interval))
  }
  const [regexFilterValue, setRegexFilterValue] = createSignal("")
  const regexFilter = createMemo(() => {
    try {
      return new RegExp(regexFilterValue())
    } catch {
      return undefined
    }
  })
  const [showOnlyMine, setShowOnlyMine] = createSignal(false)
  const taskFilter = createMemo(() => {
    const regex = regexFilter()
    const mine = showOnlyMine()
    return (task: TaskInfo): boolean =>
      !!regex?.test(task.name) && (!mine || task.creator === me().username)
  })
  const filteredTask = createMemo(() => {
    return tasks().filter(taskFilter()).sort(curSorter())
  })
  const selected = createMemo(() =>
    filteredTask().filter((task) => task.local.selected),
  )
  const retryable = createMemo(() => selected().filter(isRetryable))
  const allSelected = createMemo(
    () => selected().length > 0 && selected().length === filteredTask().length,
  )
  const isIndeterminate = createMemo(
    () => selected().length > 0 && !allSelected(),
  )
  const selectAll = (v: boolean) =>
    setTasks(
      tasks().map((task) => {
        if (taskFilter()(task)) {
          task.local.selected = v
        }
        return task
      }),
    )
  const allExpanded = createMemo(
    () =>
      filteredTask().length > 0 &&
      filteredTask().every((task) => task.local.expanded),
  )
  const expandAll = (v: boolean) =>
    setTasks(
      tasks().map((task) => {
        if (taskFilter()(task)) {
          task.local.expanded = v
        }
        return task
      }),
    )
  const failed = createMemo(() =>
    filteredTask().filter(
      (task) => task.state === TaskStateEnum.Failed && isRetryable(task),
    ),
  )
  const succeeded = createMemo(() =>
    filteredTask().filter((task) => task.state === TaskStateEnum.Succeeded),
  )
  const [applying, setApplying] = createSignal(false)
  // Limit every bulk operation to the matching rows, including across pages.
  const apply = async (
    action: "cancel" | "delete" | "retry",
    scope: TaskInfo[],
  ) => {
    if (applying() || !scope.length) return
    setApplying(true)
    const resp = await r.post<never, Resp<Record<string, string>>>(
      `/task/${props.type}/${action}_some`,
      scope.map((task) => task.id),
    )
    setApplying(false)
    handleResp(resp, (errors) => {
      Object.entries(errors).forEach(([id, message]) =>
        notify.error(`${id}: ${message}`),
      )
      props.onChanged()
    })
  }
  const [page, setPage] = createSignal(1)
  const pageSize = 20
  createEffect(on([regexFilterValue, showOnlyMine], () => setPage(1)))
  createEffect(() => {
    const lastPage = Math.max(1, Math.ceil(filteredTask().length / pageSize))
    if (page() > lastPage) setPage(lastPage)
  })
  const operateName = props.done === "undone" ? "cancel" : "delete"
  const curTasks = createMemo(() => {
    const start = (page() - 1) * pageSize
    const end = start + pageSize
    return filteredTask().slice(start, end)
  })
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
        setPage(1)
      },
    }
  }
  const getLocalSetter = (id: string) => {
    return (l: TaskLocal) =>
      setTasks(
        tasks().map((t) => {
          if (t.id === id) {
            t.local = l
          }
          return t
        }),
      )
  }
  return (
    <VStack class="task-section" w="$full" alignItems="start" spacing="$2">
      <HStack w="$full" justifyContent="space-between">
        <Heading size="lg">
          {t(`tasks.${props.done}`)} · {filteredTask().length}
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
      <Show when={tasks().length}>
        <HStack class="task-tools" w="$full" gap="$2" flexWrap="wrap">
          <Show when={props.done === "done"}>
            <Show when={props.canRetry}>
              <Button
                size="sm"
                disabled={applying() || !failed().length}
                onClick={() => apply("retry", failed())}
              >
                {t("tasks.retry_failed")}
              </Button>
            </Show>
            <Button
              size="sm"
              colorScheme="danger"
              disabled={applying() || !filteredTask().length}
              onClick={() => apply("delete", filteredTask())}
            >
              {t("global.clear")}
            </Button>
            <Button
              size="sm"
              colorScheme="success"
              disabled={applying() || !succeeded().length}
              onClick={() => apply("delete", succeeded())}
            >
              {t("tasks.clear_succeeded")}
            </Button>
          </Show>
          <Show when={props.done === "done" && props.canRetry}>
            <Button
              size="sm"
              class="task-selection"
              data-selected={selected().length}
              disabled={applying() || !retryable().length}
              onClick={() => apply("retry", retryable())}
            >
              {t("tasks.retry_selected")}
            </Button>
          </Show>
          <Button
            size="sm"
            class="task-selection"
            data-selected={selected().length}
            colorScheme="warning"
            disabled={applying() || !selected().length}
            onClick={() => apply(operateName, selected())}
          >
            {t(`tasks.${operateName}_selected`)}
            <Show when={selected().length}> ({selected().length})</Show>
          </Button>
          <Input
            size="sm"
            flex="1 1 9rem"
            aria-label={t("tasks.filter")}
            placeholder={t(`tasks.filter`)}
            value={regexFilterValue()}
            onInput={(e) => setRegexFilterValue(e.currentTarget.value)}
            invalid={!regexFilter()}
          />
          <Show when={me().role === 2}>
            <Checkbox
              checked={showOnlyMine()}
              onChange={(e: any) =>
                setShowOnlyMine(e.target.checked as boolean)
              }
            >
              {t(`tasks.show_only_mine`)}
            </Checkbox>
          </Show>
        </HStack>
        <Show when={!regexFilter()}>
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
                disabled={filteredTask().length === 0}
                checked={allSelected()}
                indeterminate={isIndeterminate()}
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
                disabled={filteredTask().length === 0}
              >
                {allExpanded() ? t(`tasks.fold_all`) : t(`tasks.expand_all`)}
              </Button>
            </Flex>
          </div>
          <Show when={regexFilter() && !loading() && !filteredTask().length}>
            <Text p="$3" fontSize="$sm" color="$neutral11">
              {uxText("暂无任务", "No tasks", "暫無任務")}
            </Text>
          </Show>
          {curTasks().map((task) => (
            <Task
              {...task}
              {...props}
              setLocal={getLocalSetter(task.id)}
              onChanged={props.onChanged}
            />
          ))}
        </VStack>
        <Paginator
          total={filteredTask().length}
          current={page()}
          defaultPageSize={pageSize}
          onChange={(p) => {
            setPage(p)
          }}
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
