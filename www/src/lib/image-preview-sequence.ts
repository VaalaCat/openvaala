import { createContext } from "react"

export interface PreviewableImage {
  key: string
  src: string
  alt?: string
}

export const ImagePreviewSequenceContext = createContext<
  (() => PreviewableImage[]) | undefined
>(undefined)
