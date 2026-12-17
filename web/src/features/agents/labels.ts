/** Labels of an agent are edited as text, one key=value per line. */

export function formatLabels(labels: Record<string, string> | null | undefined): string {
  return Object.entries(labels ?? {})
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
}

/** parseLabels reads key=value lines; blank lines and # comments are skipped. */
export function parseLabels(text: string): { labels: Record<string, string>; error?: undefined } | { labels?: undefined; error: string } {
  const labels: Record<string, string> = {}
  const lines = text.split('\n')
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!.trim()
    if (!line || line.startsWith('#')) continue
    const eq = line.indexOf('=')
    const key = eq > 0 ? line.slice(0, eq).trim() : ''
    if (!key) return { error: `Line ${i + 1}: write key=value, such as gpu=true` }
    if (/\s/.test(key)) return { error: `Line ${i + 1}: a key has no spaces` }
    labels[key] = line.slice(eq + 1).trim()
  }
  return { labels }
}
