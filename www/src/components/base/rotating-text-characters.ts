export type RotatingCharacter = {
  id: number
  gap?: boolean
  code?: boolean
  value: string
}

export type RotatingTextMode = "diff" | "replace"

export const rotatingCharacterDuration = 0.2

// 按字素顺序安排本批动画。
export function scheduleRotatingCharacters(
  entering: readonly RotatingCharacter[],
  exiting: readonly RotatingCharacter[]
) {
  // 1. 短文本每字错开 15ms，最后一个字素最多晚 120ms 开始。
  const count = Math.max(entering.length, exiting.length)
  const stagger = Math.min(0.015, 0.12 / Math.max(1, count - 1))
  return {
    enterDelays: new Map(
      entering.map(({ id }, index) => [id, index * stagger])
    ),
    exitDelays: new Map(exiting.map(({ id }, index) => [id, index * stagger])),
    duration: count ? (count - 1) * stagger + rotatingCharacterDuration : 0,
  }
}

const graphemeSegmenter = new Intl.Segmenter(undefined, {
  granularity: "grapheme",
})
const maxVisibleCharacters = 160
const maxMatchingCells = (maxVisibleCharacters + 1) ** 2

// 按切换模式匹配字素，再按顺序生成进入和退出文字。
export function reconcileRotatingCharacters(
  previous: readonly RotatingCharacter[],
  text: string,
  nextID: number,
  {
    codeRanges = [],
    gaps = new Set(),
    mode = "diff",
    sameActionAppend = false,
    matchByPlaceValue = false,
  }: {
    codeRanges?: readonly [number, number][]
    gaps?: ReadonlySet<number>
    mode?: RotatingTextMode
    sameActionAppend?: boolean
    matchByPlaceValue?: boolean
  } = {}
) {
  // 1. 展示最多 160 个完整字素，长文字末尾省略，随即停止分词。
  const values: string[] = []
  let truncated = false
  for (const { segment } of graphemeSegmenter.segment(text)) {
    if (values.length === maxVisibleCharacters) {
      values[maxVisibleCharacters - 1] = "…"
      truncated = true
      break
    }
    values.push(segment)
  }

  // 2. 逐位匹配计数，逐字匹配普通文本；整段模式仅复用同一动作的尾部追加。
  const lastIndex = maxVisibleCharacters - 1
  const isAppend =
    !matchByPlaceValue &&
    previous.length > 0 &&
    previous.every(
      ({ value }, index) =>
        value === values[index] ||
        (mode === "replace" &&
          sameActionAppend &&
          truncated &&
          index === lastIndex)
    )
  const matches =
    mode === "diff"
      ? matchByPlaceValue
        ? matchSharedDigits(previous, values)
        : matchSharedCharacters(previous, values)
      : isAppend && sameActionAppend
        ? new Map(previous.map((character, index) => [index, character]))
        : new Map<number, RotatingCharacter>()

  // 3. 复用已匹配的标识，并按文字顺序列出进入和离开的字素。
  let offset = 0
  const characters = values.map((value, index) => {
    const previous = matches.get(index)
    const code = codeRanges.some(([from, to]) => offset >= from && offset < to)
    const gap = gaps.has(offset)
    offset += value.length
    if (
      previous?.value === value &&
      !!previous.code === code &&
      !!previous.gap === gap
    )
      return previous
    return {
      id: previous?.id ?? nextID++,
      value,
      ...(code && { code }),
      ...(gap && { gap }),
    }
  })
  const retainedIDs = new Set(Array.from(matches.values(), ({ id }) => id))
  return {
    characters,
    nextID,
    entering: characters.filter(({ id }) => !retainedIDs.has(id)),
    exiting: previous.filter(({ id }) => !retainedIDs.has(id)),
    isAppend: isAppend && (mode === "diff" || sameActionAppend),
    replaceLine: mode === "replace" && !(isAppend && sameActionAppend),
  }
}

// 从个位开始匹配同一数位上的数字。
function matchSharedDigits(
  previous: readonly RotatingCharacter[],
  values: readonly string[]
) {
  // 1. 仅保留数位和值都相同的数字。
  const matches = new Map<number, RotatingCharacter>()
  const offset = previous.length - values.length
  values.forEach((value, index) => {
    const digit = previous[index + offset]
    if (digit?.value === value) matches.set(index, digit)
  })
  return matches
}

// 匹配共同前后缀，再匹配两者之间的共同子序列。
function matchSharedCharacters(
  previous: readonly RotatingCharacter[],
  values: readonly string[]
) {
  // 1. 直接复用相同前后缀。
  const matches = new Map<number, RotatingCharacter>()
  let prefixLength = 0
  while (
    prefixLength < previous.length &&
    previous[prefixLength].value === values[prefixLength]
  ) {
    matches.set(prefixLength, previous[prefixLength])
    prefixLength++
  }
  let previousEnd = previous.length
  let nextEnd = values.length
  while (
    previousEnd > prefixLength &&
    nextEnd > prefixLength &&
    previous[previousEnd - 1].value === values[nextEnd - 1]
  ) {
    matches.set(--nextEnd, previous[--previousEnd])
  }

  // 2. 在可见字素数量对应的矩阵内匹配最长公共子序列。
  const previousLength = previousEnd - prefixLength
  const nextLength = nextEnd - prefixLength
  if ((previousLength + 1) * (nextLength + 1) <= maxMatchingCells) {
    const lengths = Array.from(
      { length: previousLength + 1 },
      () => new Uint32Array(nextLength + 1)
    )
    for (let before = previousLength - 1; before >= 0; before--) {
      for (let after = nextLength - 1; after >= 0; after--) {
        lengths[before][after] =
          previous[prefixLength + before].value === values[prefixLength + after]
            ? lengths[before + 1][after + 1] + 1
            : Math.max(lengths[before + 1][after], lengths[before][after + 1])
      }
    }
    let before = 0
    let after = 0
    while (before < previousLength && after < nextLength) {
      if (
        previous[prefixLength + before].value === values[prefixLength + after]
      ) {
        matches.set(prefixLength + after, previous[prefixLength + before])
        before++
        after++
      } else if (lengths[before + 1][after] >= lengths[before][after + 1]) {
        before++
      } else {
        after++
      }
    }
  }

  return matches
}
