import { createContext, type ReactNode } from "react"

export interface PreviewableImage {
  key: string
  src: string
  alt?: string
}

export const ImagePreviewSequenceContext = createContext<
  | {
      getImages(): PreviewableImage[]
      renderSource(
        src: string,
        imageKey: string | undefined,
        render: (src: string) => ReactNode
      ): ReactNode
    }
  | undefined
>(undefined)
