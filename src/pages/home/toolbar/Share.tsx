import { useFetch, useRouter, useT, useUtil } from "~/hooks"
import {
  bus,
  handleResp,
  makeTemplateData,
  newShare,
  notify,
  pathJoin,
  r,
  randomPwd,
} from "~/utils"
import {
  batch,
  createResource,
  createSignal,
  Match,
  onCleanup,
  Show,
  Switch,
} from "solid-js"
import {
  Button,
  createDisclosure,
  HStack,
  IconButton,
  Input,
  Modal,
  ModalBody,
  ModalContent,
  ModalFooter,
  ModalHeader,
  ModalOverlay,
  Select,
  Text,
  Textarea,
  VStack,
} from "@hope-ui/solid"
import {
  ExtractFolder,
  OrderBy,
  OrderDirection,
  PResp,
  Share as ShareType,
  ShareInfo,
} from "~/types"
import { createStore } from "solid-js/store"
import { getSetting, me, selectedObjs, userCan } from "~/store"
import { TbRefresh } from "solid-icons/tb"
import { SelectOptions } from "~/components"
import { createShareExpiration, ShareExpiration } from "~/components/ShareExpiration"

export const Share = () => {
  const t = useT()
  const [link, setLink] = createSignal("")
  const { pathname, isShare } = useRouter()
  const handler = (name: string) => {
    if (
      name === "share" &&
      userCan("share") &&
      !isShare() &&
      selectedObjs().length
    ) {
      batch(() => {
        setLink("")
        expiration.reset()
        setShare(
          newShare(
            selectedObjs().map((obj) =>
              pathJoin(me().base_path, pathname(), obj.name),
            ),
          ),
        )
      })
      onOpen()
    }
  }
  bus.on("tool", handler)
  onCleanup(() => {
    bus.off("tool", handler)
  })
  const { isOpen, onOpen, onClose } = createDisclosure()
  // Load the summary renderer before creating a share so a failed chunk
  // cannot leave a successfully created share without its link.
  const [templates] = createResource(isOpen, () =>
    import("~/utils/share-template").catch((error) => {
      notify.error(error.message)
      return undefined
    }),
  )
  const { copy } = useUtil()
  const expiration = createShareExpiration()
  const [share, setShare] = createStore<ShareType>(newShare())
  const [okLoading, ok] = useFetch((): PResp<ShareInfo> => {
    return r.post(`/share/create`, share)
  })
  return (
    <Modal
      blockScrollOnMount={false}
      opened={isOpen()}
      onClose={onClose}
      size={{
        "@initial": "xs",
        "@md": "md",
        "@lg": "lg",
        "@xl": "xl",
        "@2xl": "2xl",
      }}
    >
      <ModalOverlay />
      <ModalContent
        maxW="calc(100vw - 24px)"
        maxH="calc(100dvh - 32px)"
        my="$4"
      >
        <ModalHeader>{t("home.toolbar.share")}</ModalHeader>
        <Switch
          fallback={
            <>
              <ModalBody>
                <Textarea variant="filled" value={link()} readonly />
              </ModalBody>
              <ModalFooter display="flex" gap="$2">
                <Button
                  colorScheme="primary"
                  onClick={() => {
                    copy(link())
                  }}
                >
                  {t("shares.copy_msg")}
                </Button>
                <Button colorScheme="info" onClick={onClose}>
                  {t("global.confirm")}
                </Button>
              </ModalFooter>
            </>
          }
        >
          <Match when={link() === ""}>
            <ModalBody overflowY="auto">
              <VStack spacing="$1" alignItems="flex-start">
                <Show when={userCan("customize_share_id")}>
                  <Text size="sm">{t("shares.id")}</Text>
                  <Input
                    size="sm"
                    aria-label={t("shares.id")}
                    value={share.id ?? ""}
                    maxLength={64}
                    placeholder={t("shares.id_placeholder")}
                    onInput={(e) => setShare("id", e.currentTarget.value)}
                  />
                </Show>
                <Text size="sm">{t("shares.remark")}</Text>
                <Textarea
                  size="sm"
                  value={share.remark}
                  onInput={(e) => {
                    setShare("remark", e.currentTarget.value)
                  }}
                />
                <Text size="sm">{t("shares.extract_folder")}</Text>
                <Select
                  size="sm"
                  value={share.extract_folder}
                  onChange={(e) => {
                    setShare("extract_folder", e)
                  }}
                >
                  <SelectOptions
                    options={[
                      {
                        key: ExtractFolder.Front,
                        label: t("shares.extract_folders.front"),
                      },
                      {
                        key: ExtractFolder.Back,
                        label: t("shares.extract_folders.back"),
                      },
                    ]}
                  />
                </Select>
                <Text size="sm">{t("shares.order_by")}</Text>
                <Select
                  size="sm"
                  value={share.order_by}
                  onChange={(e) => {
                    setShare("order_by", e)
                  }}
                >
                  <SelectOptions
                    options={[
                      { key: OrderBy.Name, label: t("shares.order_bys.name") },
                      { key: OrderBy.Size, label: t("shares.order_bys.size") },
                      {
                        key: OrderBy.Modified,
                        label: t("shares.order_bys.modified"),
                      },
                    ]}
                  />
                </Select>
                <Text size="sm">{t("shares.order_direction")}</Text>
                <Select
                  size="sm"
                  value={share.order_direction}
                  onChange={(e) => {
                    setShare("order_direction", e)
                  }}
                >
                  <SelectOptions
                    options={[
                      {
                        key: OrderDirection.Asc,
                        label: t("shares.order_directions.asc"),
                      },
                      {
                        key: OrderDirection.Desc,
                        label: t("shares.order_directions.desc"),
                      },
                    ]}
                  />
                </Select>
                <Text size="sm">{t("shares.pwd")}</Text>
                <HStack spacing="$1" w="$full">
                  <Input
                    size="sm"
                    aria-label={t("shares.pwd")}
                    value={share.pwd}
                    onInput={(e) => {
                      setShare("pwd", e.currentTarget.value)
                    }}
                  />
                  <IconButton
                    colorScheme="neutral"
                    size="sm"
                    aria-label="random"
                    icon={<TbRefresh />}
                    onClick={() => {
                      setShare("pwd", randomPwd())
                    }}
                  />
                </HStack>
                <Text size="sm">{t("shares.max_accessed")}</Text>
                <Input
                  type="number"
                  size="sm"
                  aria-label={t("shares.max_accessed")}
                  min={0}
                  value={share.max_accessed}
                  onInput={(e) => {
                    setShare("max_accessed", Number(e.currentTarget.value))
                  }}
                />
                <Text size="xs" color="$neutral11">
                  {t("shares.access_hint")}
                </Text>
                <ShareExpiration state={expiration} action="confirm" />
                <Text size="sm">{t("shares.readme")}</Text>
                <Textarea
                  size="sm"
                  value={share.readme}
                  onInput={(e) => {
                    setShare("readme", e.currentTarget.value)
                  }}
                />
                <Text size="sm">{t("shares.header")}</Text>
                <Textarea
                  size="sm"
                  value={share.header}
                  onInput={(e) => {
                    setShare("header", e.currentTarget.value)
                  }}
                />
              </VStack>
            </ModalBody>
            <ModalFooter display="flex" gap="$2">
              <Button colorScheme="neutral" onClick={onClose}>
                {t("global.cancel")}
              </Button>
              <Button
                colorScheme="info"
                disabled={
                  templates.loading ||
                  !templates() ||
                  okLoading() ||
                  expiration.error() ||
                  !Number.isSafeInteger(share.max_accessed) ||
                  share.max_accessed < 0
                }
                loading={templates.loading || okLoading()}
                onClick={async () => {
                  const renderer = templates()
                  if (!renderer) return
                  const expires = expiration.resolve()
                  if (expires === undefined) return
                  setShare("expires", expires)
                  const resp = await ok()
                  if (resp.code === 409) {
                    notify.error(t("shares.id_taken"))
                    return
                  }
                  handleResp(resp, (data) => {
                    const templateData = makeTemplateData(data, {
                      site_title: getSetting("site_title"),
                    })
                    const msg = renderer.matchTemplate(
                      getSetting("share_summary_content"),
                      templateData,
                    )
                    setLink(msg)
                  })
                }}
              >
                {t("global.confirm")}
              </Button>
            </ModalFooter>
          </Match>
        </Switch>
      </ModalContent>
    </Modal>
  )
}
