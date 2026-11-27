export interface FileSortState {
  orderBy: "name" | "size" | "modified"
  reverse: boolean
}
export function parseFileSortState(value: string | null): FileSortState | null {
  if (!value) return null
  try {
    const state = JSON.parse(value)
    return state &&
      ["name", "size", "modified"].includes(state.orderBy) &&
      typeof state.reverse === "boolean"
      ? { orderBy: state.orderBy, reverse: state.reverse }
      : null
  } catch {
    return null
  }
}

export function loadSortState(directory: string): FileSortState | null {
  try {
    return parseFileSortState(localStorage.getItem(`dir_sort_${directory}`))
  } catch (err) {
    console.warn("failed to read sort config:", err)
    return null
  }
}

export function saveSortState(directory: string, state: FileSortState) {
  try {
    localStorage.setItem(`dir_sort_${directory}`, JSON.stringify(state))
  } catch (err) {
    console.warn("failed to save sort config:", err)
  }
}
