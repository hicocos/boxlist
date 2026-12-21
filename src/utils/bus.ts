import mitt from "mitt"
import type { RemoveTask, TorrentInfo } from "~/types"

type Events = {
  to: string
  gallery: string
  tool: string
  removal: RemoveTask
  pathname: string
  extract: string
  torrent_parsed: { torrentData: string; info: TorrentInfo }
}

export const bus = mitt<Events>()
