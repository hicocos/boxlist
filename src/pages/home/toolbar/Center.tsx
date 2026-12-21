import { Box, HStack, useColorModeValue } from "@hope-ui/solid"
import { createMemo, For, Show } from "solid-js"
import {
  checkboxOpen,
  haveSelected,
  objStore,
  selectAll,
  selectedObjs,
  State,
  userCan,
} from "~/store"
import { CopyLink } from "./CopyLink"
import { CenterIcon } from "./Icon"
import { bus } from "~/utils"
import { uxText } from "~/utils/ux"
import { Download } from "./Download"
import { Motion, Presence } from "solid-motionone"
import { useRouter } from "~/hooks"
import { useReducedMotion } from "~/hooks/useReducedMotion"
import { canUseSelectionAction } from "./operations"

export const Center = () => {
  const reducedMotion = useReducedMotion()
  const show = createMemo(
    () =>
      [State.Folder, State.FetchingMore].includes(objStore.state) &&
      checkboxOpen() &&
      haveSelected(),
  )
  const selectedCount = createMemo(() => selectedObjs().length)
  const { isShare } = useRouter()
  return (
    <Presence exitBeforeEnter>
      <Show when={show()}>
        <Box
          class="center-toolbar"
          pos="fixed"
          zIndex="calc($overlay - 1)"
          bottom="max(16px, env(safe-area-inset-bottom, 0px))"
          left="50%"
          w="max-content"
          color="$neutral11"
          transform="translateX(-50%)"
        >
          <Box
            as={Motion.div}
            initial={
              reducedMotion()
                ? { opacity: 1, scale: 1, y: 0 }
                : { opacity: 0, scale: 0.9, y: 10 }
            }
            animate={{ opacity: 1, scale: 1, y: 0 }}
            exit={{ opacity: 0, scale: 0.9 }}
            // @ts-ignore
            transition={{ duration: reducedMotion() ? 0 : 0.2 }}
          >
            <HStack
              p="$2"
              bgColor={useColorModeValue("white", "#000000d0")()}
              spacing="$1"
              shadow="0px 10px 30px -5px rgba(0, 0, 0, 0.3)"
              rounded="$lg"
              css={{
                backdropFilter: "blur(8px)",
              }}
            >
              <span class="center-toolbar-count" aria-live="polite">
                {uxText(
                  `已选 ${selectedCount()}`,
                  `${selectedCount()} selected`,
                  `已選 ${selectedCount()}`,
                )}
              </span>
              <Show when={!isShare()}>
                <For
                  each={
                    ["rename", "move", "copy", "delete", "decompress"] as const
                  }
                >
                  {(name) => (
                    <Show when={canUseSelectionAction(name)}>
                      <CenterIcon
                        name={name}
                        onClick={() => {
                          bus.emit("tool", name)
                        }}
                      />
                    </Show>
                  )}
                </For>
              </Show>
              <Show when={userCan("share") && !isShare()}>
                <CenterIcon
                  name="share"
                  onClick={() => {
                    bus.emit("tool", "share")
                  }}
                />
              </Show>
              <CopyLink />
              <Download />
              <CenterIcon
                name="cancel_select"
                onClick={() => {
                  selectAll(false)
                }}
              />
            </HStack>
          </Box>
        </Box>
      </Show>
    </Presence>
  )
}
