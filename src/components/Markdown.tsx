import { Box, Button, HStack, Icon, useColorModeValue } from "@hope-ui/solid"
import { FiCheck, FiCopy, FiList } from "solid-icons/fi"
import { uxText } from "~/utils/ux"
import { createStorageSignal } from "@solid-primitives/storage"
import { clsx } from "clsx"
import {
  For,
  Show,
  createEffect,
  createMemo,
  createSignal,
  on,
  onCleanup,
  onMount,
} from "solid-js"
import { Portal } from "solid-js/web"
import { useFileToolbarSlot } from "~/pages/home/file/toolbar-slot"
import { useParseText, useRouter } from "~/hooks"
import { useScrollListener } from "~/pages/home/toolbar/BackTop.jsx"
import { getMainColor, getSettingBool, me, objStore } from "~/store"
import {
  api,
  encodePath,
  notify,
  pathDir,
  pathJoin,
  pathResolve,
} from "~/utils"
import { isReaderImage } from "~/pages/reader/reader-utils"
import { isMobile } from "~/utils/compatibility.js"
import { EncodingSelect } from "."
import type { RenderedMarkdown } from "./markdown-render"
import { useReducedMotion } from "~/hooks/useReducedMotion"

type TocItem = { indent: number; heading: HTMLElement }

const [isTocVisible, setVisible] = createSignal(false)
const [isTocDisabled, setTocDisabled] = createStorageSignal(
  "isMarkdownTocDisabled",
  true,
  {
    serializer: (v: boolean) => JSON.stringify(v),
    deserializer: (v) => JSON.parse(v),
  },
)

export { isTocVisible, setTocDisabled }

function MarkdownToc(props: {
  disabled?: boolean
  markdownRef: HTMLDivElement
}) {
  if (props.disabled || isMobile) return null
  const reducedMotion = useReducedMotion()

  const [tocList, setTocList] = createSignal<TocItem[]>([])

  // The body mounts only after parsing. Keep the actual heading nodes so
  // duplicate titles and headings without generated IDs are unambiguous.
  onMount(() => {
    const headings = props.markdownRef.querySelectorAll<HTMLElement>(
      ".markdown-body :is(h1, h2, h3)",
    )
    if (headings.length < 2) return
    const items = Array.from(headings, (heading) => ({
      heading,
      indent: Number(heading.tagName[1]),
    }))
    const minLevel = items.reduce((min, item) => Math.min(min, item.indent), 3)
    setTocList(
      items.map((item) => ({ ...item, indent: item.indent - minLevel })),
    )
    useScrollListener(() => setVisible(window.scrollY > 100), {
      immediate: true,
    })
    onCleanup(() => setVisible(false))
  })

  const handleAnchor = (item: TocItem) => {
    const navBottom = Math.max(
      document.querySelector(".nav")?.getBoundingClientRect().bottom ?? 0,
      0,
    )
    window.scrollBy({
      behavior: reducedMotion() ? "auto" : "smooth",
      top: item.heading.getBoundingClientRect().y - navBottom,
    })
  }

  // Keep the floating panel outside the transformed file preview container.
  return (
    <Show when={!isTocDisabled() && isTocVisible()}>
      <Portal>
        <nav
          class="markdown-toc"
          aria-label={uxText("目录", "Table of contents", "目錄")}
          style={{ color: getMainColor() }}
        >
          <Icon as={FiList} boxSize="$5" aria-hidden="true" />
          <ul>
            <For each={tocList()}>
              {(item) => (
                <li style={{ "padding-inline-start": `${item.indent * 15}px` }}>
                  <button
                    type="button"
                    onClick={(event) => {
                      handleAnchor(item)
                      if (event.detail) event.currentTarget.blur()
                    }}
                  >
                    {item.heading.textContent}
                  </button>
                </li>
              )}
            </For>
          </ul>
        </nav>
      </Portal>
    </Show>
  )
}

async function highlightCode(root: HTMLElement) {
  const blocks = root.querySelectorAll<HTMLElement>(
    'pre code[class*="language-"]',
  )
  const candidates: { el: HTMLElement; language: string }[] = []
  for (const el of blocks) {
    const language = Array.from(el.classList)
      .find((name) => name.startsWith("language-"))
      ?.slice("language-".length)
      .toLowerCase()
    if (
      language &&
      ![
        "plain",
        "plaintext",
        "text",
        "txt",
        "log",
        "csv",
        "tsv",
        "mermaid",
      ].includes(language)
    ) {
      candidates.push({ el, language })
    }
  }
  if (!candidates.length) return
  let { default: hljs } = await import("highlight.js/lib/common")
  if (candidates.some(({ language }) => !hljs.getLanguage(language))) {
    hljs = (await import("highlight.js")).default
  }
  for (const { el, language } of candidates) {
    if (el.isConnected && hljs.getLanguage(language)) hljs.highlightElement(el)
  }
}

export function Markdown(props: {
  children?: string | ArrayBuffer
  class?: string
  ext?: string
  readme?: boolean
  toc?: boolean
  sanitize?: boolean
}) {
  const [encoding, setEncoding] = createSignal<string>("utf-8")
  const [show, setShow] = createSignal(false)
  const [failed, setFailed] = createSignal(false)
  const [markdownHTML, setMarkdownHTML] = createSignal<string>("")
  const mermaidTheme = useColorModeValue("default", "dark")
  const { isString, text } = useParseText(props.children)
  const { pathname, isShare } = useRouter()

  const source = createMemo(() => text(encoding()))
  const language = () => {
    const ext = props.ext?.toLowerCase()
    return ext === "md" ? undefined : ext
  }
  const resolveImage = (url: string) => {
    if (/^(?:data:image\/|(?:https?:)?\/\/)/i.test(url)) return url
    // Resolve ".." and absolute links inside the share before reattaching
    // its ID. A shared document cannot request files from the viewer's drive.
    const share = isShare() ? pathname().split("/").slice(0, 3).join("/") : ""
    const dir = props.readme ? pathname() : pathDir(pathname())
    const resolved = pathResolve(
      url.startsWith("/") ? "/" : encodePath(dir.slice(share.length), true),
      url,
    )
    if (
      (props.ext || props.readme) &&
      !("archive" in objStore.obj) &&
      isReaderImage({ name: resolved, is_dir: false })
    ) {
      try {
        const path = decodeURIComponent(resolved)
        if (share || !path.startsWith("/@")) return { path: share + path }
      } catch {
        // A literal percent in a link may not be a valid URI escape.
      }
    }
    if (share) return `${api}/sd${encodePath(share.slice(3), true)}${resolved}`
    return `${api}/d${pathJoin(encodePath(me().base_path, true), resolved)}`
  }

  createEffect(
    on([source, mermaidTheme, language], ([content, theme, lang]) => {
      let active = true
      let releaseImages: (() => void) | undefined
      onCleanup(() => {
        active = false
        releaseImages?.()
      })
      setShow(false)
      setFailed(false)

      const render = async () => {
        let result: RenderedMarkdown | undefined
        if (lang) {
          await import("./markdown.css")
        } else {
          const { renderMarkdown } = await import("./markdown-render")
          if (!active) return
          result = await renderMarkdown(
            content,
            props.sanitize || getSettingBool("filter_readme_scripts"),
            resolveImage,
          )
        }
        if (!active) return
        if (result) setMarkdownHTML(result.html)
        setShow(true)
        const root = markdownRef()!
        releaseImages = result?.loadImages(root)
        await highlightCode(root).catch((err) =>
          console.warn("Code highlighting failed", err),
        )
        if (!active) return
        if (result?.hasMermaid && window.mermaid) {
          window.mermaid.initialize({ startOnLoad: false, theme })
          await window.mermaid.run({
            nodes: root.querySelectorAll(".language-mermaid"),
          })
        }
        if (active) window.onMDRender?.()
      }
      void render().catch((err) => {
        if (!active) return
        console.warn("Markdown rendering failed", err)
        setFailed(true)
      })
    }),
  )

  const [markdownRef, setMarkdownRef] = createSignal<HTMLDivElement>()
  const [copied, setCopied] = createSignal(false)
  const toolbarSlot = useFileToolbarSlot()
  const showToolbar = () => !isString && !props.readme
  createEffect(() => {
    if (!toolbarSlot) return
    const active = showToolbar() && Boolean(toolbarSlot.mount())
    toolbarSlot.setHasExtras(active)
    onCleanup(() => {
      toolbarSlot.setHasExtras(false)
    })
  })
  const copySource = async () => {
    const content = text(encoding())
    if (!content) return
    try {
      await navigator.clipboard.writeText(content)
      setCopied(true)
      notify.success(uxText("已复制内容", "Copied content", "已複製內容"))
      setTimeout(() => setCopied(false), 1800)
    } catch {
      notify.error(uxText("复制失败", "Copy failed", "複製失敗"))
    }
  }
  const renderToolbar = () => (
    <div class="markdown-toolbar">
      <Button
        type="button"
        size="sm"
        colorScheme="neutral"
        data-glass-cta="secondary"
        leftIcon={<Icon as={copied() ? FiCheck : FiCopy} />}
        onClick={() => void copySource()}
      >
        {copied()
          ? uxText("已复制", "Copied", "已複製")
          : uxText("复制内容", "Copy", "複製內容")}
      </Button>
      <EncodingSelect
        inline
        class="markdown-encoding-box"
        encoding={encoding()}
        setEncoding={setEncoding}
        referenceText={props.children}
      />
    </div>
  )

  return (
    <Box
      ref={(r: HTMLDivElement) => setMarkdownRef(r)}
      class="markdown"
      pos="relative"
      w="$full"
    >
      <Show when={showToolbar()}>
        <Show
          when={toolbarSlot?.mount()}
          fallback={
            <HStack
              w="$full"
              justifyContent="flex-end"
              alignItems="center"
              spacing="$2"
              mb="$2"
            >
              {renderToolbar()}
            </HStack>
          }
        >
          {(mount) => <Portal mount={mount()}>{renderToolbar()}</Portal>}
        </Show>
      </Show>
      <Show when={show()}>
        <Show
          when={language()}
          fallback={
            <>
              <Box
                class={clsx("markdown-body", props.class)}
                innerHTML={markdownHTML()}
              />
              <MarkdownToc disabled={!props.toc} markdownRef={markdownRef()!} />
            </>
          }
        >
          {(lang) => (
            <Box class={clsx("markdown-body", props.class)}>
              <pre>
                <code class={`language-${lang()}`}>{source()}</code>
              </pre>
            </Box>
          )}
        </Show>
      </Show>
      <Show when={failed() && !show()}>
        <pre style={{ "white-space": "pre-wrap", "overflow-wrap": "anywhere" }}>
          {source()}
        </pre>
      </Show>
      <Show when={!isString && props.readme}>
        <EncodingSelect
          encoding={encoding()}
          setEncoding={setEncoding}
          referenceText={props.children}
        />
      </Show>
    </Box>
  )
}
