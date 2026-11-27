import {
  VStack,
  Input,
  Heading,
  HStack,
  IconButton,
  Checkbox,
  Text,
  Badge,
  Progress,
  ProgressIndicator,
  Button,
  Box,
  Stack,
} from "@hope-ui/solid"
import { createSignal, For, Show } from "solid-js"
import { usePath, useRouter, useT } from "~/hooks"
import { getMainColor, uploadConfig, setUploadConfig } from "~/store"
import {
  RiDocumentFolderUploadFill,
  RiDocumentFileUploadFill,
} from "solid-icons/ri"
import { getFileSize, notify, pathJoin } from "~/utils"
import { uxText } from "~/utils/ux"
import { asyncPool } from "~/utils/async_pool"
import { createStore } from "solid-js/store"
import { UploadFileProps, StatusBadge } from "./types"
import { droppedFiles, selectedFile, type UploadSource } from "./util"
import { SelectWrapper } from "~/components"
import { getUploads } from "./uploads"

const UploadFile = (props: UploadFileProps & { onRetry?: () => void }) => {
  const t = useT()
  return (
    <VStack
      w="$full"
      spacing="$1"
      rounded="$lg"
      border="1px solid $neutral7"
      alignItems="start"
      p="$2"
      _hover={{
        border: `1px solid ${getMainColor()}`,
      }}
    >
      <Text
        css={{
          wordBreak: "break-all",
        }}
      >
        {props.path}
      </Text>
      <HStack spacing="$2" w="$full" justifyContent="space-between">
        <HStack spacing="$2">
          <Badge colorScheme={StatusBadge[props.status]}>
            {t(`home.upload.${props.status}`)}
          </Badge>
          <Text>{getFileSize(props.speed)}/s</Text>
        </HStack>
        <HStack spacing="$2">
          <Show when={props.status === "error" && props.onRetry}>
            <Button
              compact
              size="xs"
              colorScheme="accent"
              onClick={() => props.onRetry?.()}
            >
              {t("home.upload.retry")}
            </Button>
          </Show>
          <Text color="$neutral11">{getFileSize(props.size)}</Text>
        </HStack>
      </HStack>
      <Progress
        w="$full"
        trackColor="$info3"
        rounded="$full"
        value={props.progress}
        size="sm"
      >
        <ProgressIndicator color={getMainColor()} rounded="$md" />
        {/* <ProgressLabel /> */}
      </Progress>
      <Text color="$danger10">{props.msg}</Text>
    </VStack>
  )
}

function createUploadRow(source: UploadSource, directory: string) {
  const [state, setState] = createStore<UploadFileProps>({
    path: source.path,
    size: source.file.size,
    progress: 0,
    speed: 0,
    status: "pending",
  })
  return {
    file: source.file,
    directory,
    state,
    setState,
  }
}

type UploadRow = ReturnType<typeof createUploadRow>

const Upload = () => {
  const t = useT()
  const { pathname } = useRouter()
  const { refresh } = usePath()
  const [drag, setDrag] = createSignal(false)
  const [uploading, setUploading] = createSignal(false)
  const [rows, setRows] = createSignal<UploadRow[]>([])
  const finished = (row: UploadRow) =>
    row.state.status === "success" || row.state.status === "error"
  const allDone = () => rows().every(finished)
  let fileInput!: HTMLInputElement
  let folderInput!: HTMLInputElement

  const uploaders = getUploads()
  const [curUploader, setCurUploader] = createSignal(uploaders[0])
  const asTaskUnsupported = () => curUploader()?.name === "Multipart"

  const runUploads = async (batch: UploadRow[]) => {
    const directory = batch[0].directory
    const uploader = curUploader().upload
    const asTask = !asTaskUnsupported() && uploadConfig.asTask
    const { overwrite, rapid } = uploadConfig
    const uploadRow = async ({ file, state, setState }: UploadRow) => {
      setState({ status: "uploading", msg: "", progress: 0, speed: 0 })
      try {
        const target = pathJoin(directory, state.path)
        const err = await uploader(target, file, setState, asTask, overwrite, rapid)
        if (err) throw err
        setState({ status: "success", progress: 100 })
        return true
      } catch (error) {
        setState({
          status: "error",
          msg: error instanceof Error ? error.message : String(error),
        })
        return false
      }
    }
    let changed = false
    for await (const success of asyncPool(3, batch, uploadRow)) {
      if (success) changed = true
    }
    if (changed && pathname() === directory) {
      void refresh()
      // Some drivers publish a torrent sidecar shortly after the upload.
      setTimeout(() => {
        if (pathname() === directory) void refresh(undefined, true)
      }, 5000)
    }
  }

  const addFiles = (files: UploadSource[], directory: string) => {
    if (!files.length) return
    const batch = files.map((source) => createUploadRow(source, directory))
    setRows((previous) => previous.concat(batch))
    setUploading(true)
    void runUploads(batch)
  }

  const handleDrop = async (event: DragEvent) => {
    event.preventDefault()
    event.stopPropagation()
    setDrag(false)
    const directory = pathname()
    if (!event.dataTransfer) return
    try {
      const files = await droppedFiles(event.dataTransfer)
      if (files.length) addFiles(files, directory)
      else notify.warning(t("home.upload.no_files_drag"))
    } catch (error) {
      notify.error(error instanceof Error ? error.message : String(error))
    }
  }
  return (
    <VStack w="$full" pb="$2" spacing="$2">
      <HStack
        w="$full"
        px="$3"
        py="$1_5"
        rounded="$md"
        bgColor="var(--glass-control-bg, var(--hope-colors-neutral2))"
        border="1px solid var(--glass-control-border, var(--hope-colors-neutral5))"
        spacing="$2"
        fontSize="$xs"
        color="$neutral11"
      >
        <Text flexShrink={0} fontWeight="$semibold">
          {uxText("目标目录：", "Destination: ", "目標目錄：")}
        </Text>
        <Text
          css={{
            overflow: "hidden",
            textOverflow: "ellipsis",
            whiteSpace: "nowrap",
          }}
          title={pathname()}
        >
          {pathname()}
        </Text>
      </HStack>
      <Show
        when={!uploading()}
        fallback={
          <>
            <HStack spacing="$2">
              <Button
                colorScheme="accent"
                onClick={() => {
                  setRows((previous) => previous.filter((row) => !finished(row)))
                }}
              >
                {t("home.upload.clear_done")}
              </Button>
              <Show when={allDone()}>
                <Button
                  onClick={() => {
                    setUploading(false)
                  }}
                >
                  {t("home.upload.back")}
                </Button>
              </Show>
            </HStack>
            <For each={rows()}>
              {(row) => (
                <UploadFile
                  {...row.state}
                  onRetry={() => void runUploads([row])}
                />
              )}
            </For>
          </>
        }
      >
        <Input
          type="file"
          multiple
          ref={fileInput}
          display="none"
          onChange={(e) => {
            addFiles(Array.from(e.currentTarget.files ?? [], selectedFile), pathname())
          }}
        />
        <Input
          type="file"
          multiple
          // @ts-ignore
          webkitdirectory
          ref={folderInput}
          display="none"
          onChange={(e) => {
            addFiles(Array.from(e.currentTarget.files ?? [], selectedFile), pathname())
          }}
        />
        <VStack
          w="$full"
          justifyContent="center"
          border={`2px dashed ${drag() ? getMainColor() : "$neutral8"}`}
          rounded="$lg"
          spacing="$4"
          p="$6"
          minH="$56"
          onDragOver={(e: DragEvent) => {
            e.preventDefault()
            setDrag(true)
          }}
          onDragLeave={() => {
            setDrag(false)
          }}
          onDrop={handleDrop}
        >
          <Show
            when={!drag()}
            fallback={<Heading>{t("home.upload.release")}</Heading>}
          >
            <Heading size="lg" textAlign="center">
              {t("home.upload.upload-tips")}
            </Heading>
            <Box w={{ "@initial": "80%", "@md": "30%" }}>
              <SelectWrapper
                value={curUploader()?.name}
                onChange={(name) => {
                  setCurUploader(
                    uploaders.find((uploader) => uploader.name === name)!,
                  )
                }}
                options={uploaders.map((uploader) => {
                  return {
                    label: uploader.name,
                    value: uploader.name,
                  }
                })}
              />
            </Box>
            <HStack spacing="$4">
              <VStack spacing="$2" alignItems="center">
                <IconButton
                  compact
                  size="xl"
                  aria-label={t("home.upload.upload_folder")}
                  colorScheme="accent"
                  icon={<RiDocumentFolderUploadFill size="1.2em" />}
                  onClick={() => {
                    folderInput.click()
                  }}
                />
                <Text fontSize="$sm" color="$neutral11" textAlign="center">
                  {t("home.upload.upload_folder")}
                </Text>
              </VStack>

              <VStack spacing="$2" alignItems="center">
                <IconButton
                  compact
                  size="xl"
                  aria-label={t("home.upload.upload_files")}
                  icon={<RiDocumentFileUploadFill size="1.2em" />}
                  onClick={() => {
                    fileInput.click()
                  }}
                />
                <Text fontSize="$sm" color="$neutral11" textAlign="center">
                  {t("home.upload.upload_files")}
                </Text>
              </VStack>
            </HStack>
            <Stack
              spacing={{ "@initial": "$2", "@md": "$4" }}
              direction={{ "@initial": "column", "@md": "row" }}
            >
              <Checkbox
                checked={!asTaskUnsupported() && uploadConfig.asTask}
                disabled={asTaskUnsupported()}
                title={
                  asTaskUnsupported()
                    ? uxText(
                        "分片上传模式暂不支持添加为后台任务",
                        "Multipart upload handles progress directly and does not use background tasks",
                        "分片上傳模式暫不支援新增為背景任務",
                      )
                    : undefined
                }
                onChange={() => {
                  setUploadConfig({ asTask: !uploadConfig.asTask })
                }}
              >
                {t("home.upload.add_as_task")}
              </Checkbox>
              <Checkbox
                checked={uploadConfig.overwrite}
                onChange={() => {
                  setUploadConfig({ overwrite: !uploadConfig.overwrite })
                }}
              >
                {t("home.conflict_policy.overwrite_existing")}
              </Checkbox>
              <Checkbox
                checked={uploadConfig.rapid}
                onChange={() => {
                  setUploadConfig({ rapid: !uploadConfig.rapid })
                }}
              >
                {t("home.upload.try_rapid")}
              </Checkbox>
            </Stack>
          </Show>
        </VStack>
      </Show>
    </VStack>
  )
}

export default Upload
