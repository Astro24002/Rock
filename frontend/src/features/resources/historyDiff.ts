import { diffLines } from 'diff'

interface Line { number:number; text:string }
interface Row { left?:Line; right?:Line; changed:boolean }

export function compareYaml(before:string, after:string) {
  const parts = diffLines(before, after, {timeout:300, maxEditLength:2000})
  // Bound the number of DOM nodes for ConfigMaps with very large embedded files.
  if (!parts || parts.reduce((n, part) => n + part.count, 0) > 20000) return
  const rows:Row[] = []
  const hunks:number[] = []
  let left = 0, right = 0, added = 0, removed = 0
  const lines = (text:string) => text.replace(/\n$/, '').split('\n')
  for (let i = 0; i < parts.length;) {
    const part = parts[i]
    if (!part.added && !part.removed) {
      for (const text of lines(part.value)) {
        rows.push({left:{number:++left,text},right:{number:++right,text},changed:false})
      }
      i++
      continue
    }
    // Pair all adjacent edits, padding the shorter side until the next common line.
    const oldLines:string[] = [], newLines:string[] = []
    while (i < parts.length && (parts[i].added || parts[i].removed)) {
      const edit = parts[i++]
      const target = edit.added ? newLines : oldLines
      target.push(...lines(edit.value))
    }
    hunks.push(rows.length)
    added += newLines.length
    removed += oldLines.length
    for (let n = 0; n < Math.max(oldLines.length, newLines.length); n++) {
      rows.push({
        left:n < oldLines.length ? {number:++left,text:oldLines[n]} : undefined,
        right:n < newLines.length ? {number:++right,text:newLines[n]} : undefined,
        changed:true,
      })
    }
  }
  return {rows,hunks,added,removed}
}
