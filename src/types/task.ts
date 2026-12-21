export interface TaskInfo {
  id: string
  name: string
  creator: string
  creator_role: number
  state: number
  can_retry?: boolean
  status: string
  progress: number
  start_time: string | null
  end_time: string | null
  total_bytes: number
  error: string
}

export interface RemoveTask extends TaskInfo {
  removal: {
    dir: string
    selected: number
    objects: boolean
    scanning: boolean
    total: number
    deleted: number
    failed: number
    retries: number
    throttled: boolean
    current?: string
  }
}
