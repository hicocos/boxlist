import {
  Badge,
  Button,
  Center,
  Checkbox,
  Divider,
  Flex,
  Grid,
  GridItem,
  Heading,
  HStack,
  Progress,
  ProgressIndicator,
  Spacer,
  Text,
  VStack,
} from "@hope-ui/solid"
import { For, Show } from "solid-js"
import { useT, useFetch } from "~/hooks"
import { PEmptyResp, TaskInfo } from "~/types"
import { handleResp, notify, r } from "~/utils"
import { TaskAttribute, TaskLocalSetter, TasksProps } from "./Tasks"
import { me } from "~/store"
import { uxText } from "~/utils/ux"

export enum TaskStateEnum {
  Pending,
  Running,
  Succeeded,
  Canceling,
  Canceled,
  Errored,
  Failing,
  Failed,
  WaitingRetry,
  BeforeRetry,
}

const StateMap: Record<
  string,
  | "primary"
  | "accent"
  | "neutral"
  | "success"
  | "info"
  | "warning"
  | "danger"
  | undefined
> = {
  [TaskStateEnum.Failed]: "danger",
  [TaskStateEnum.Succeeded]: "success",
  [TaskStateEnum.Canceled]: "neutral",
}

const Creator = (props: { name: string; role: number }) => {
  if (props.role < 0) return null
  const roleColors = ["info", "neutral", "accent"]
  return (
    <Badge
      colorScheme={roleColors[props.role] as any}
      css={{
        overflow: "hidden",
        whiteSpace: "nowrap",
        textOverflow: "ellipsis",
      }}
    >
      {props.name}
    </Badge>
  )
}

export const TaskState = (props: { state: number }) => {
  const t = useT()
  return (
    <Badge colorScheme={StateMap[props.state] ?? "info"}>
      {t(`tasks.state.${props.state}`)}
    </Badge>
  )
}

export type TaskOrderBy = "name" | "creator" | "state" | "progress"

export interface TaskCol {
  name: TaskOrderBy | "speed" | "operation"
  textAlign: "left" | "right" | "center"
}

export const cols: TaskCol[] = [
  {
    name: "name",
    textAlign: "left",
  },
  { name: "creator", textAlign: "center" },
  { name: "state", textAlign: "center" },
  { name: "progress", textAlign: "left" },
  { name: "speed", textAlign: "center" },
  { name: "operation", textAlign: "right" },
]

export interface TaskLocal {
  selected: boolean
  expanded: boolean
}

const toTimeNumber = (n: number) => {
  return Math.floor(n).toString().padStart(2, "0")
}

const getTimeStr = (millisecond: number) => {
  const sec = (millisecond / 1000) % 60
  const min = (millisecond / 1000 / 60) % 60
  const hour = millisecond / 1000 / 3600
  return `${toTimeNumber(hour)}:${toTimeNumber(min)}:${toTimeNumber(sec)}`
}

export const isRetryable = (task: TaskInfo) =>
  task.can_retry ?? task.state === TaskStateEnum.Failed

const taskSteps: Record<string, string> = {
  "getting src object": "source",
  "src object is dir, listing objs": "list",
  "getting src object link": "link",
  "walking and decompressing": "decompress",
  uploading: "upload",
}

export const Task = (props: TaskAttribute & TasksProps & TaskLocalSetter) => {
  const t = useT()
  const step = taskSteps[props.status]
  const operateName = props.done === "undone" ? "cancel" : "delete"
  const canRetry = props.canRetry && props.done === "done" && isRetryable(props)
  const progress =
    props.state === TaskStateEnum.Succeeded
      ? 100
      : Math.min(100, Math.max(0, props.progress))
  const [operateLoading, operate] = useFetch((): PEmptyResp =>
    r.post(`/task/${props.type}/${operateName}?tid=${props.id}`),
  )
  const [retryLoading, retry] = useFetch((): PEmptyResp =>
    r.post(`/task/${props.type}/retry?tid=${props.id}`),
  )
  const matches: RegExpMatchArray | null = props.name.match(
    props.nameAnalyzer.regex,
  )
  const title =
    matches === null ? props.name : props.nameAnalyzer.title(matches)
  const startTime =
    props.start_time === null ? -1 : new Date(props.start_time).getTime()
  const endTime =
    props.end_time === null
      ? new Date().getTime()
      : new Date(props.end_time).getTime()
  let speedText = "-"
  const parseSpeedText = (timeDelta: number, lengthDelta: number) => {
    if (timeDelta <= 0 || lengthDelta < 0) return "-"
    let delta = lengthDelta / timeDelta
    const units = ["B/s", "KiB/s", "MiB/s", "GiB/s", "TiB/s", "PiB/s", "EiB/s"]
    const k = 1024
    let unit_i = 0
    while (unit_i < units.length - 1 && delta >= k) {
      delta /= k
      unit_i++
    }
    return `${delta.toFixed(2)} ${units[unit_i]}`
  }
  if (props.done === "done") {
    if (
      props.start_time !== props.end_time &&
      progress > 0 &&
      startTime !== -1
    ) {
      const timeDelta = (endTime - startTime) / 1000
      const lengthDelta = (props.total_bytes * progress) / 100
      speedText = parseSpeedText(timeDelta, lengthDelta)
    }
  } else if (
    props.prevProgress !== undefined &&
    props.prevFetchTime !== undefined
  ) {
    const timeDelta = (props.curFetchTime - props.prevFetchTime) / 1000
    const lengthDelta =
      ((progress - props.prevProgress) * props.total_bytes) / 100
    speedText = parseSpeedText(timeDelta, lengthDelta)
  }
  return (
    <>
      <div class="task-row">
        <HStack class="task-name" spacing="$1">
          <Checkbox
            aria-label={title}
            on:click={(e: MouseEvent) => {
              e.stopPropagation()
            }}
            checked={props.local.selected}
            onChange={(e: any) => {
              props.setLocal({
                selected: e.target.checked as boolean,
                expanded: props.local.expanded,
              })
            }}
          />
          <Heading
            size="sm"
            title={title}
            css={{
              whiteSpace: "nowrap",
              overflow: "hidden",
              textOverflow: "ellipsis",
            }}
          >
            {title}
          </Heading>
        </HStack>
        <Show when={me().role === 2}>
          <Center class="task-creator">
            <Creator name={props.creator} role={props.creator_role} />
          </Center>
        </Show>
        <Center class="task-state">
          <TaskState state={props.state} />
        </Center>
        <div class="task-progress">
          <Progress
            w="$full"
            aria-label={t("tasks.attr.progress")}
            trackColor="$info3"
            rounded="$full"
            size="sm"
            value={progress}
            mr="$1"
          >
            <ProgressIndicator color="$info8" rounded="$md" />
          </Progress>
          <span>{Math.round(progress * 10) / 10}%</span>
        </div>
        <Center class="task-speed">
          <Text
            size="sm"
            css={{
              whiteSpace: "nowrap",
              overflow: "hidden",
              textOverflow: "ellipsis",
            }}
          >
            {speedText}
          </Text>
        </Center>
        <Flex class="task-actions" gap="$1">
          <Spacer />
          <Show when={canRetry}>
            <Button
              size="sm"
              disabled={operateLoading()}
              loading={retryLoading()}
              onClick={async () => {
                const resp = await retry()
                handleResp(resp, () => {
                  notify.info(t("tasks.retry"))
                  props.onChanged()
                })
              }}
            >
              {t(`tasks.retry`)}
            </Button>
          </Show>
          <Button
            size="sm"
            colorScheme="danger"
            loading={operateLoading()}
            disabled={retryLoading() || props.state === TaskStateEnum.Canceling}
            onClick={async () => {
              const resp = await operate()
              handleResp(resp, () => {
                if (operateName === "cancel")
                  notify.info(
                    uxText(
                      "已请求取消任务",
                      "Cancellation requested",
                      "已要求取消任務",
                    ),
                  )
                else notify.success(t("global.delete_success"))
                props.onChanged()
              })
            }}
          >
            {t(`global.${operateName}`)}
          </Button>
          <Button
            size="sm"
            colorScheme="neutral"
            aria-expanded={props.local.expanded}
            onClick={() => {
              props.setLocal({
                selected: props.local.selected,
                expanded: !props.local.expanded,
              })
            }}
          >
            {props.local.expanded ? t(`tasks.fold`) : t(`tasks.expand`)}
          </Button>
        </Flex>
      </div>
      <Show when={props.local.expanded}>
        <VStack
          css={{ wordBreak: "break-all", fontSize: "0.8em" }}
          w="$full"
          pl="$2"
          pr="$2"
        >
          <Grid
            class="task-details"
            templateColumns="min-content minmax(0, 1fr)"
            w="$full"
            columnGap="$4"
            mb="$2"
          >
            <Show when={startTime !== -1}>
              <GridItem
                color="$neutral11"
                textAlign="right"
                css={{ whiteSpace: "nowrap" }}
              >
                {t(`tasks.attr.time_elapsed`)}
              </GridItem>
              <GridItem color="$neutral11">
                {getTimeStr(endTime - startTime)}
              </GridItem>
            </Show>
            <Show when={matches !== null}>
              <For each={Object.entries(props.nameAnalyzer.attrs)}>
                {(entry) => {
                  const value = entry[1](matches as RegExpMatchArray)
                  return value === undefined ? null : (
                    <>
                      <GridItem
                        color="$neutral11"
                        textAlign="right"
                        css={{ whiteSpace: "nowrap" }}
                      >
                        {entry[0]}
                      </GridItem>
                      <GridItem color="$neutral11">{value}</GridItem>
                    </>
                  )
                }}
              </For>
            </Show>
            <Show when={props.status}>
              <GridItem
                color="$neutral11"
                textAlign="right"
                css={{ whiteSpace: "nowrap" }}
              >
                {t(
                  props.done === "done"
                    ? "tasks.attr.last_step"
                    : "tasks.attr.status",
                )}
              </GridItem>
              <GridItem color="$neutral11">
                {step ? t("tasks.steps." + step) : props.status}
              </GridItem>
            </Show>
            <Show when={props.error}>
              <GridItem
                color="$danger9"
                textAlign="right"
                css={{ whiteSpace: "nowrap" }}
              >
                {t(`tasks.attr.err`)}
              </GridItem>
              <GridItem color="$danger9">{props.error}</GridItem>
            </Show>
          </Grid>
          <Divider />
        </VStack>
      </Show>
    </>
  )
}
