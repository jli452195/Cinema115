import { ref, toValue, watch, type MaybeRefOrGetter } from 'vue'

export interface ScrollCollapseOptions {
  /** 暂停监听（例如弹层打开锁滚期间），恢复时自动对齐当前位置。 */
  paused?: MaybeRefOrGetter<boolean>
  /** 滚过该像素后收起。 */
  collapseAt?: number
  /** 回到顶部小于该像素时展开，与 collapseAt 形成迟滞区避免边界抖动。 */
  expandAt?: number
}

/** 纯位置驱动的滚动收起状态：离开顶部后保持收起不因中途上滑误展，支持翻页回顶无动画静默就位。 */
export function useScrollCollapse(
  enabled: MaybeRefOrGetter<boolean>,
  options: ScrollCollapseOptions = {},
) {
  const collapseAt = options.collapseAt ?? 56
  const expandAt = options.expandAt ?? 28

  const collapsed = ref(false)
  const silent = ref(false)
  let frame1: number | undefined
  let frame2: number | undefined

  function cancelSilentFrames() {
    if (frame1 !== undefined) {
      cancelAnimationFrame(frame1)
      frame1 = undefined
    }
    if (frame2 !== undefined) {
      cancelAnimationFrame(frame2)
      frame2 = undefined
    }
  }

  function currentY() {
    return Math.max(0, window.scrollY)
  }

  function syncFromPosition(force = false) {
    if (!toValue(enabled)) {
      collapsed.value = false
      return
    }
    const y = currentY()
    const maxScroll = Math.max(0, document.documentElement.scrollHeight - window.innerHeight)

    if (maxScroll <= collapseAt) {
      collapsed.value = false
      return
    }

    if (force) {
      collapsed.value = y > collapseAt
      return
    }

    if (!collapsed.value && y > collapseAt) {
      collapsed.value = true
    } else if (collapsed.value && y < expandAt) {
      collapsed.value = false
    }
  }

  function onScroll() {
    if (!toValue(enabled) || toValue(options.paused)) return
    syncFromPosition(silent.value)
  }

  /** 在路由翻页回顶或恢复滚动位置时，临时关闭过渡并静默对齐状态。 */
  function syncSilently() {
    if (!toValue(enabled)) {
      collapsed.value = false
      silent.value = false
      return
    }
    cancelSilentFrames()
    silent.value = true
    syncFromPosition(true)
    // 等待路由滚动完成并绘制至少一帧无过渡画面后再恢复动效。
    frame1 = requestAnimationFrame(() => {
      frame1 = undefined
      syncFromPosition(true)
      frame2 = requestAnimationFrame(() => {
        frame2 = undefined
        syncFromPosition(true)
        silent.value = false
      })
    })
  }

  watch(
    () => toValue(enabled),
    (active, _, onCleanup) => {
      cancelSilentFrames()
      silent.value = false
      if (!active) {
        collapsed.value = false
        return
      }
      syncSilently()
      window.addEventListener('scroll', onScroll, { passive: true })
      onCleanup(() => {
        cancelSilentFrames()
        window.removeEventListener('scroll', onScroll)
      })
    },
    { immediate: true },
  )

  watch(
    () => toValue(options.paused),
    (isPaused, wasPaused) => {
      if (wasPaused && !isPaused) syncFromPosition()
    },
  )

  return { collapsed, silent, syncSilently }
}
