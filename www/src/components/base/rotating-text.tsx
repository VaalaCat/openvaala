import { summaryText, type SummaryPart } from "@/lib/summary-text"
import {
  AnimatePresence,
  motion,
  useIsPresent,
  usePresenceData,
} from "motion/react"
import { forwardRef, useEffect, useState } from "react"
import { cn } from "@/lib/utils"
import {
  reconcileRotatingCharacters,
  rotatingCharacterDuration as characterDuration,
  scheduleRotatingCharacters,
  type RotatingCharacter,
  type RotatingTextMode,
} from "./rotating-text-characters"

type RotatingTextProps = {
  text: string | SummaryPart[]
  transitionKey: string
  matchByPlaceValue?: boolean
  className?: string
  exitDelayMs?: number
  mode?: RotatingTextMode
}

type RotatingTextInput = {
  styleKey: string
  text: string
  key: string
  matchByPlaceValue: boolean
  codeRanges: [number, number][]
  gaps: Set<number>
}

type TextPresentation = {
  input: RotatingTextInput
  shown: RotatingTextInput
  pendingAppend?: RotatingTextInput
  lineID: number
  characters: RotatingCharacter[]
  nextID: number
  enterDelays: Map<number, number>
  rollDuration: number
  glyphExitDelays: Map<number, number>
  lineExitDelays: Map<number, number>
  isStreamingAppend: boolean
}

const ease = [0.22, 1, 0.36, 1] as const

// 逐字滚动切换文字，可按差量或整段播放，并延迟空值退场。
export function RotatingText({
  text: content,
  transitionKey,
  matchByPlaceValue = false,
  className,
  exitDelayMs = 0,
  mode = "diff",
}: RotatingTextProps) {
  const parts = typeof content === "string" ? [content] : content
  const text = parts.map(summaryText).join(" ")
  const codeRanges: [number, number][] = []
  let offset = 0
  for (const part of parts) {
    const end = offset + summaryText(part).length
    if (typeof part !== "string") codeRanges.push([offset, end])
    offset = end + 1
  }
  const gaps = new Set<number>()
  let boundary = -1
  for (const part of parts.slice(0, -1)) {
    boundary += 1 + summaryText(part).length
    gaps.add(boundary)
  }
  const input = {
    styleKey: `${codeRanges.join(";")}/${[...gaps]}`,
    text,
    key: transitionKey,
    matchByPlaceValue,
    codeRanges,
    gaps,
  }
  // 1. 记录最新输入，延迟清空时仍展示上一段文字。
  const [presentation, setPresentation] = useState<TextPresentation>(() => {
    const { characters, nextID, entering } = reconcileRotatingCharacters(
      [],
      text,
      0,
      {
        codeRanges,
        gaps,
        mode,
      }
    )
    const { enterDelays, duration } = scheduleRotatingCharacters(
      mode === "replace" ? entering : [],
      []
    )
    return {
      input,
      shown: input,
      lineID: 0,
      characters,
      nextID,
      enterDelays,
      rollDuration: duration,
      glyphExitDelays: new Map(),
      lineExitDelays: new Map(),
      isStreamingAppend: false,
    }
  })
  if (
    presentation.input.styleKey !== input.styleKey ||
    presentation.input.text !== text ||
    presentation.input.key !== transitionKey ||
    presentation.input.matchByPlaceValue !== matchByPlaceValue ||
    (!text && presentation.shown.text && exitDelayMs <= 0)
  ) {
    const next = { ...presentation, input }
    setPresentation(
      !text && exitDelayMs > 0 ? next : updatePresentation(next, input, mode)
    )
  }
  // 2. 当前批结束后才播放最新的待入场追加；等待期间的增量合并为一批。
  const { rollDuration, enterDelays } = presentation
  useEffect(() => {
    if (!rollDuration) return
    const timer = window.setTimeout(
      () => {
        setPresentation((latest) => {
          if (latest.enterDelays !== enterDelays) return latest
          const settled = { ...latest, rollDuration: 0 }
          return latest.pendingAppend
            ? updatePresentation(settled, latest.pendingAppend, mode)
            : settled
        })
      },
      Math.ceil(rollDuration * 1000)
    )
    return () => window.clearTimeout(timer)
  }, [rollDuration, enterDelays, mode])

  // 3. 空值只启动退场延迟；等待期间仍可完成已经收到的追加。
  const hasShownText = !!presentation.shown.text
  useEffect(() => {
    if (text || !hasShownText || exitDelayMs <= 0) return
    const timer = window.setTimeout(() => {
      setPresentation((latest) =>
        !latest.input.text && latest.shown.text
          ? updatePresentation(latest, latest.input, mode)
          : latest
      )
    }, exitDelayMs)
    return () => window.clearTimeout(timer)
  }, [text, exitDelayMs, hasShownText, mode])

  // 4. 变化字进入和退出，共同文字保留原节点。
  if (!hasShownText && presentation.lineExitDelays.size === 0) return null
  const instant = presentation.isStreamingAppend
  const animateSize = mode === "diff" && presentation.lineExitDelays.size === 0
  const layoutTransition = { duration: instant ? 0 : characterDuration, ease }
  return (
    <motion.span
      data-rotating-text=""
      layout={animateSize && !instant ? "size" : false}
      transition={{ layout: layoutTransition }}
      className={cn(
        "relative inline-block h-lh max-w-full min-w-0 overflow-hidden align-bottom text-ui",
        className
      )}
    >
      <span data-rotating-text-label="" className="sr-only select-none">
        {text}
      </span>
      <motion.span
        data-rotating-text-current={hasShownText ? "" : undefined}
        aria-hidden="true"
        layout={animateSize && !instant ? "position" : false}
        transition={{ layout: layoutTransition }}
        className={cn(
          "relative grid h-full min-w-0 grid-cols-[minmax(0,1fr)] overflow-hidden text-start text-ellipsis whitespace-pre",
          !text && "pointer-events-none select-none"
        )}
      >
        <AnimatePresence
          custom={presentation.lineExitDelays}
          onExitComplete={() => {
            setPresentation((latest) =>
              latest.lineExitDelays === presentation.lineExitDelays
                ? { ...latest, lineExitDelays: new Map() }
                : latest
            )
          }}
        >
          {presentation.characters.length > 0 && (
            <RotatingLine
              key={presentation.lineID}
              presentation={presentation}
              mode={mode}
              onGlyphExitsComplete={() => {
                setPresentation((latest) =>
                  latest.glyphExitDelays === presentation.glyphExitDelays
                    ? { ...latest, glyphExitDelays: new Map() }
                    : latest
                )
              }}
            />
          )}
        </AnimatePresence>
      </motion.span>
    </motion.span>
  )
}

// 整行退场保留原有布局宽度，同行更新只让变化字素脱离布局。
function RotatingLine({
  presentation,
  mode,
  onGlyphExitsComplete,
}: {
  presentation: TextPresentation
  mode: RotatingTextMode
  onGlyphExitsComplete: () => void
}) {
  const isLinePresent = useIsPresent()
  const lineExitDelays: Map<number, number> = usePresenceData()
  const instant = presentation.isStreamingAppend
  const glyphs = presentation.characters.map((character) => (
    <RotatingLetter
      key={character.id}
      character={character}
      enterDelay={presentation.enterDelays.get(character.id)}
      animateLayout={mode === "diff" && isLinePresent && !instant}
    />
  ))
  return (
    <span className="relative col-start-1 row-start-1 min-w-0 overflow-hidden text-ellipsis">
      {mode === "replace" ? (
        glyphs
      ) : (
        <AnimatePresence
          propagate
          mode={isLinePresent ? "popLayout" : "sync"}
          custom={isLinePresent ? presentation.glyphExitDelays : lineExitDelays}
          onExitComplete={onGlyphExitsComplete}
        >
          {isLinePresent ? glyphs : null}
        </AnimatePresence>
      )}
    </span>
  )
}

// 字素在原位退出，保留文字节点由 Motion 继续调整位置。
const RotatingLetter = forwardRef<
  HTMLSpanElement,
  {
    character: RotatingCharacter
    enterDelay?: number
    animateLayout: boolean
  }
>(function RotatingLetter({ character, enterDelay, animateLayout }, ref) {
  // 1. 退出字素从选择和交互中移除，动画结束后由 Motion 卸载。
  const isPresent = useIsPresent()
  return (
    <motion.span
      ref={ref}
      data-rotating-text-character=""
      data-rotating-text-exit={isPresent ? undefined : ""}
      aria-hidden="true"
      layout={animateLayout ? "position" : false}
      initial={enterDelay === undefined ? false : { y: "100%", opacity: 0 }}
      animate={{ y: 0, opacity: 1 }}
      exit="exit"
      variants={{
        exit: (delays: Map<number, number>) => ({
          y: "-100%",
          opacity: 0,
          transition: {
            duration: characterDuration,
            delay: delays.get(character.id) ?? 0,
            ease,
          },
        }),
      }}
      transition={{
        duration: characterDuration,
        delay: enterDelay ?? 0,
        ease,
        layout: { duration: characterDuration, delay: 0, ease },
      }}
      className={cn(
        "inline-block",
        character.code && "text-code",
        character.gap && "w-1",
        !isPresent && "pointer-events-none select-none"
      )}
    >
      {character.value}
    </motion.span>
  )
})

// 匹配展示文字并计算本次进入、退出字素的错开时间。
function updatePresentation(
  previous: TextPresentation,
  next: RotatingTextInput,
  mode: RotatingTextMode
): TextPresentation {
  const { text, key, matchByPlaceValue, codeRanges, gaps } = next
  // 1. 相同标识的尾部追加保留前缀，其余变化按字素匹配。
  const diff = reconcileRotatingCharacters(
    previous.characters,
    text,
    previous.nextID,
    {
      codeRanges,
      gaps,
      mode,
      matchByPlaceValue,
      sameActionAppend:
        previous.shown.key === key &&
        text.length > previous.shown.text.length &&
        text.startsWith(previous.shown.text),
    }
  )
  const isStreamingAppend = previous.shown.key === key && diff.isAppend
  // 2. 同键追加在当前批结束前只记录最新文字，不改正在播放的字素。
  if (isStreamingAppend && previous.rollDuration)
    return { ...previous, pendingAppend: next }

  // 3. 只为这次真正开始的动画计算入场和退场时间。
  const replaceLine = diff.replaceLine || !text
  const { enterDelays, exitDelays, duration } = scheduleRotatingCharacters(
    diff.entering,
    diff.exiting
  )
  return {
    input: previous.input,
    shown: next,
    lineID: replaceLine ? previous.lineID + 1 : previous.lineID,
    characters: diff.characters,
    nextID: diff.nextID,
    enterDelays,
    rollDuration: duration,
    glyphExitDelays: replaceLine
      ? new Map()
      : diff.exiting.length
        ? new Map([...previous.glyphExitDelays, ...exitDelays])
        : previous.glyphExitDelays,
    lineExitDelays:
      replaceLine && diff.exiting.length
        ? new Map([...previous.lineExitDelays, ...exitDelays])
        : previous.lineExitDelays,
    isStreamingAppend,
  }
}
