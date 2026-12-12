import axios from "axios"
import rehypeRaw from "rehype-raw"
import rehypeSanitize, { defaultSchema } from "rehype-sanitize"
import rehypeStringify from "rehype-stringify"
import remarkGfm from "remark-gfm"
import remarkParse from "remark-parse"
import remarkRehype, { defaultHandlers } from "remark-rehype"
import { unified } from "unified"
import { useCDN } from "~/hooks"
import { getLinkByDirAndObj } from "~/hooks/useLink"
import { password } from "~/store"
import { fsGet, loadCSS, loadScriptIIFE, notify, pathDir } from "~/utils"
import "./markdown.css"

const MERMAID_PATTERN = /```mermaid[\s\S]*?```/i
const MATH_PATTERN = /\$\$[\s\S]+?\$\$|\$[^$\n]+?\$/
const IMAGE_REQUEST_LIMIT = 4

const { katexCSSPath, mermaidJSPath } = useCDN()

export interface RenderedMarkdown {
  html: string
  hasMermaid: boolean
  loadImages: (root: HTMLElement) => (() => void) | undefined
}

// Request each visible image once per document, through the same file access
// check as the preview page. A rejected request leaves the author's alt text.
function loadImages(root: HTMLElement, paths: string[]) {
  if (!paths.length) return
  const cancel = axios.CancelToken.source()
  const pending = new Map<string, Promise<string | undefined>>()
  const visible = new Set<HTMLImageElement>()
  let active = 0
  const load = async (path: string) => {
    const response = await fsGet(path, password(), cancel.token)
    if (response.code !== 200 || response.data.is_dir) return
    if (path.startsWith("/@s/")) return response.data.raw_url
    return getLinkByDirAndObj(
      pathDir(path),
      response.data,
      "direct",
      false,
      true,
    )
  }
  const drain = () => {
    for (const image of visible) {
      if (active >= IMAGE_REQUEST_LIMIT) break
      visible.delete(image)
      observer.unobserve(image)
      const path = paths[Number(image.dataset.mdImage)]
      if (!path) continue
      let request = pending.get(path)
      if (!request) {
        request = load(path)
        pending.set(path, request)
      }
      active++
      void request
        .then((url) => {
          if (url && image.isConnected && !cancel.token.reason) image.src = url
        })
        .finally(() => {
          active--
          drain()
        })
    }
  }
  const observer = new IntersectionObserver(
    (entries) => {
      for (const { target, isIntersecting } of entries) {
        if (!(target instanceof HTMLImageElement)) continue
        if (isIntersecting) visible.add(target)
        else visible.delete(target)
      }
      drain()
    },
    { rootMargin: "320px" },
  )
  root
    .querySelectorAll("img[data-md-image]:not([src])")
    .forEach((img) => observer.observe(img))
  return () => {
    observer.disconnect()
    visible.clear()
    cancel.cancel()
  }
}

export async function renderMarkdown(
  content: string,
  sanitize: boolean,
  resolveImage: (url: string) => string | { path: string },
): Promise<RenderedMarkdown> {
  const processor = unified()
  const paths: string[] = []

  processor.use(remarkParse).use(remarkGfm)

  const hasMermaid = MERMAID_PATTERN.test(content)
  const hasMath = MATH_PATTERN.test(content)
  if (hasMath) {
    const { default: remarkMath } = await import("remark-math")
    processor.use(remarkMath)
    await loadCSS(katexCSSPath(), "katex").catch(() =>
      notify.error(
        "Failed to load KaTeX CSS, math formulas will not be rendered",
      ),
    )
  }
  if (hasMermaid) {
    await loadScriptIIFE(mermaidJSPath(), "mermaid").catch(() =>
      notify.error("Failed to load Mermaid JS, diagrams will not be rendered"),
    )
  }

  // Resolve only actual image nodes. Examples inside inline and fenced code
  // must retain their literal Markdown, including relative paths.
  const prepareImage = (image: ReturnType<typeof defaultHandlers.image>) => {
    const source = resolveImage(String(image.properties.src))
    if (typeof source === "string") {
      image.properties.src = source
    } else {
      delete image.properties.src
      image.properties.dataMdImage = paths.push(source.path) - 1
    }
    return image
  }
  processor
    .use(remarkRehype, {
      allowDangerousHtml: true,
      handlers: {
        image(state, node) {
          return prepareImage(defaultHandlers.image(state, node))
        },
        imageReference(state, node) {
          const image = defaultHandlers.imageReference(state, node)
          return !Array.isArray(image) && image.type === "element"
            ? prepareImage(image)
            : image
        },
      },
    })
    .use(rehypeRaw)

  if (sanitize)
    processor.use(rehypeSanitize, {
      ...defaultSchema,
      attributes: {
        ...defaultSchema.attributes,
        img: [...defaultSchema.attributes!.img, "dataMdImage"],
        code: [
          ["className", /^language-[\w-]+$/, "math-inline", "math-display"],
        ],
      },
    })

  if (hasMath) {
    const { default: rehypeKatex } = await import("rehype-katex")
    processor.use(rehypeKatex)
  }

  processor.use(rehypeStringify)

  const result = await processor.process(content)

  return {
    html: String(result),
    hasMermaid,
    loadImages: (root: HTMLElement) => loadImages(root, paths),
  }
}
