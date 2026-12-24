export async function copyText(value:string, parent:HTMLElement = document.body) {
  if (navigator.clipboard) return navigator.clipboard.writeText(value)
  // The Clipboard API is unavailable on private-network HTTP origins.
  const field = document.createElement('textarea')
  field.value = value
  field.className = 'clipboard-field'
  parent.append(field)
  try {
    field.select()
    if (!document.execCommand('copy')) throw new Error('Copy unavailable')
  } finally { field.remove() }
}
