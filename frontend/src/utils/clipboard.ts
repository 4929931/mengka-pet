// 复制到剪贴板：优先使用现代 Clipboard API，
// 在 HTTP（非安全上下文）或权限被拒时回退到隐藏 textarea + execCommand，
// 覆盖 iOS Safari / 旧内核浏览器等 navigator.clipboard 不可用的场景。
export async function copyToClipboard(text: string): Promise<void> {
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text)
      return
    } catch {
      // 继续走 execCommand 回退
    }
  }

  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.setAttribute('readonly', '')
  // 不可见但保持可选择，避免 iOS 上 select() 失效
  textarea.style.position = 'fixed'
  textarea.style.top = '0'
  textarea.style.left = '-9999px'
  textarea.style.opacity = '0'
  document.body.appendChild(textarea)
  try {
    textarea.focus()
    textarea.select()
    // iOS Safari 需要显式设置选区
    textarea.setSelectionRange(0, textarea.value.length)
    const ok = document.execCommand('copy')
    if (!ok) {
      throw new Error('execCommand copy rejected')
    }
  } finally {
    document.body.removeChild(textarea)
  }
}
