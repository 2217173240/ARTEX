"use client"

import { cn } from "@/lib/utils"
import { useI18n } from "@/lib/i18n"
import { Loader2Icon } from "lucide-react"

function Spinner({ className, ...props }: React.ComponentProps<"svg">) {
  const { t: uiText } = useI18n()
  return (
    <Loader2Icon
      data-slot="spinner"
      role="status"
      aria-label={uiText("加载中")}
      className={cn("size-4 animate-spin", className)}
      {...props}
    />
  )
}

export { Spinner }
