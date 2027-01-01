const minuteMs = 60_000
const hourMs = 60 * minuteMs
const dayMs = 24 * hourMs
const relativeFormats = new Map<string, Intl.RelativeTimeFormat>()
const dateFormats = new Map<string, Intl.DateTimeFormat>()

// 把毫秒时间戳显示成「5 分钟前」这样的相对时间；超过一周显示日期，不是今年的带上年份
export function formatRelativeTime(
  timestamp: number,
  language: string,
  now: number = Date.now()
): string {
  const elapsed = Math.max(0, now - timestamp)
  if (elapsed >= 7 * dayMs) return formatDate(timestamp, language, now, false)
  let relative = relativeFormats.get(language)
  if (!relative) {
    relative = new Intl.RelativeTimeFormat(language, {
      numeric: "auto",
      style: "short",
    })
    relativeFormats.set(language, relative)
  }
  if (elapsed < minuteMs) return relative.format(0, "second")
  if (elapsed < hourMs)
    return relative.format(-Math.floor(elapsed / minuteMs), "minute")
  if (elapsed < dayMs)
    return relative.format(-Math.floor(elapsed / hourMs), "hour")
  return relative.format(-Math.floor(elapsed / dayMs), "day")
}

// 显示本地日期和时分，跨年才显示年份。
export function formatShortDateTime(
  timestamp: number,
  language: string,
  now: number = Date.now()
): string {
  return formatDate(timestamp, language, now, true)
}

function formatDate(
  timestamp: number,
  language: string,
  now: number,
  withTime: boolean
) {
  const year = new Date(timestamp).getFullYear() !== new Date(now).getFullYear()
  const key = `${language}/${year}/${withTime}`
  let formatter = dateFormats.get(key)
  if (!formatter) {
    formatter = new Intl.DateTimeFormat(language, {
      year: year ? "numeric" : undefined,
      month: "short",
      day: "numeric",
      hour: withTime ? "2-digit" : undefined,
      minute: withTime ? "2-digit" : undefined,
    })
    dateFormats.set(key, formatter)
  }
  return formatter.format(timestamp)
}

// Intl.DurationFormat 还不在 TypeScript 的 lib 里，只声明这里用到的部分
type DurationFormatConstructor = new (
  language: string,
  options: { style: "narrow"; secondsDisplay?: "always" }
) => { format(duration: Record<string, number>): string }

// 把毫秒时长显示成「3m 4s」「3分钟4秒」：只保留最大的两个单位，不到一分钟只显示秒
export function formatDuration(ms: number, language: string): string {
  const { DurationFormat } = Intl as unknown as {
    DurationFormat: DurationFormatConstructor
  }
  const totalSeconds = Math.floor(ms / 1000)
  const hours = Math.floor(totalSeconds / 3600)
  const minutes = Math.floor((totalSeconds % 3600) / 60)
  const seconds = totalSeconds % 60
  if (hours > 0)
    return new DurationFormat(language, { style: "narrow" }).format({
      hours,
      minutes,
    })
  if (minutes > 0)
    return new DurationFormat(language, { style: "narrow" }).format({
      minutes,
      seconds,
    })
  return new DurationFormat(language, {
    style: "narrow",
    secondsDisplay: "always",
  }).format({ seconds })
}
