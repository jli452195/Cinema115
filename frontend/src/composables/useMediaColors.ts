import { computed, onScopeDispose, ref, watch } from 'vue'
import { argbFromHex, Hct, hexFromArgb, SchemeTonalSpot, sourceColorFromImageBytes } from '@material/material-color-utilities'

const fallbackColor = argbFromHex('#64748b')

/** 海报配色只作用于当前详情页，同时生成深浅主题。 */
export function useMediaColors(imageURL: () => string) {
  const sourceColor = ref(fallbackColor)
  let colorFrame = 0
  let colorTimer = 0
  function cancelColorRead() {
    window.cancelAnimationFrame(colorFrame)
    window.clearTimeout(colorTimer)
  }
  watch(imageURL, url => {
    cancelColorRead()
    if (!url) sourceColor.value = fallbackColor
  }, { flush: 'sync' })
  onScopeDispose(cancelColorRead)

  function readPosterColors(image: HTMLImageElement) {
    cancelColorRead()
    // 先让海报完成绘制，再从已加载图片中取色。
    colorFrame = window.requestAnimationFrame(() => {
      colorTimer = window.setTimeout(() => {
        const expected = imageURL()
        if (!expected || !image.naturalWidth || (image.currentSrc || image.src) !== expected) return
        samplePosterColors(image)
      }, 0)
    })
  }

  function samplePosterColors(image: HTMLImageElement) {
    try {
      const canvas = document.createElement('canvas')
      canvas.width = 48
      canvas.height = 72
      const context = canvas.getContext('2d', { willReadFrequently: true })
      if (!context) return
      context.drawImage(image, 0, 0, canvas.width, canvas.height)
      sourceColor.value = sourceColorFromImageBytes(context.getImageData(0, 0, canvas.width, canvas.height).data)
    } catch {
      // 浏览器不允许取色时沿用当前配色。
    }
  }

  const mediaColorStyle = computed(() => {
    const colors: Record<string, string> = {}
    for (const mode of ['light', 'dark'] as const) {
      const scheme = new SchemeTonalSpot(Hct.fromInt(sourceColor.value), mode === 'dark', 0)
      const roles = {
        surface: scheme.surface,
        'on-surface': scheme.onSurface,
        'on-surface-variant': scheme.onSurfaceVariant,
        'surface-container-low': scheme.surfaceContainerLow,
        'surface-container-high': scheme.surfaceContainerHigh,
        'surface-container-highest': scheme.surfaceContainerHighest,
        'outline-variant': scheme.outlineVariant,
        primary: scheme.primary,
        'on-primary': scheme.onPrimary,
        'primary-container': scheme.primaryContainer,
        'on-primary-container': scheme.onPrimaryContainer,
      }
      for (const [role, color] of Object.entries(roles)) colors[`--detail-${mode}-${role}`] = hexFromArgb(color)
    }
    return colors
  })

  return { mediaColorStyle, readPosterColors }
}
