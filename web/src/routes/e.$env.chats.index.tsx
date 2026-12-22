import { useState } from "react"
import { createFileRoute } from "@tanstack/react-router"
import { ChatCircleIcon, PlusIcon } from "@phosphor-icons/react"
import { ChatTable } from "@/components/chat/chat-table"
import { OfflineOff } from "@/components/offline"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"
import { EmptyState } from "@/components/empty-state"
import { ScrollArea } from "@/components/ui/scroll-area"
import { Spinner } from "@/components/ui/spinner"
import { useIsMobile } from "@/hooks/use-mobile"
import { usePendingApprovals } from "@/hooks/use-pending-approvals"
import { $api, errorMessage } from "@/lib/api/client"
import type { Chat } from "@/lib/chats"
import { useStartNewChat } from "@/lib/new-chat"
import { chatApprovals, chatStatus } from "@/lib/threads"
import { cn } from "@/lib/utils"

export const Route = createFileRoute("/e/$env/chats/")({
  component: ChatsPage,
})

type Only = "waiting" | "working"

function ChatsPage() {
  const { env } = Route.useParams()
  const chats = $api.useQuery("get", "/api/environments/{env}/chats", {
    params: { path: { env } },
  })
  const list = chats.data ?? []
  const startNewChat = useStartNewChat(env)
  // A phone has the new thread in the bar below, and filters in the title row's place.
  const phone = useIsMobile()
  const pending = usePendingApprovals().data ?? []
  const [only, setOnly] = useState<Only>()
  const is = (c: Chat, what: Only) => {
    const status = chatStatus(c, chatApprovals(c, pending).length)
    return what === "waiting"
      ? status === "waiting"
      : status === "working" || status === "background"
  }
  const count = (what: Only) => list.filter((c) => is(c, what)).length
  const shown = phone && only ? list.filter((c) => is(c, only)) : list

  return (
    <>
      <PageHeader>
        <h1 className="text-sm font-medium">Chats</h1>
        {/* While there are none, the empty list has the one button. */}
        {list.length > 0 && !phone && (
          <div className="ml-auto">
            <OfflineOff>
              <Button size="sm" onClick={startNewChat}>
                <PlusIcon />
                New chat
              </Button>
            </OfflineOff>
          </div>
        )}
      </PageHeader>
      {phone && list.length > 0 && (
        <div
          role="group"
          aria-label="Which threads"
          className="flex shrink-0 gap-2 overflow-x-auto border-b px-4 py-3"
        >
          {(
            [
              [undefined, "All"],
              ["waiting", `Need you ${count("waiting") || ""}`],
              ["working", `Working ${count("working") || ""}`],
            ] as const
          ).map(([what, label]) => (
            <button
              key={what ?? "all"}
              type="button"
              aria-pressed={only === what}
              onClick={() => setOnly(what)}
              className={cn(
                "h-10 shrink-0 rounded-md border bg-card px-3.5 font-control text-xs font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring/50",
                only === what &&
                  "border-foreground bg-foreground text-background"
              )}
            >
              {label.trim()}
            </button>
          ))}
        </div>
      )}
      <ScrollArea
        className="min-h-0 flex-1"
        viewportClassName="flex flex-col gap-4 p-4 max-md:pt-0"
      >
        <p className="max-w-3xl text-xs/relaxed text-muted-foreground max-md:hidden">
          Talk to a teammate about the work on one of its computers; it asks you
          before anything risky.{" "}
          <a
            href="https://lukaskoebe.github.io/sandbox-studio/chat/"
            target="_blank"
            rel="noreferrer"
            className="underline underline-offset-4"
          >
            Learn more
          </a>
        </p>
        {chats.isPending ? (
          <Spinner />
        ) : chats.isError ? (
          <p role="alert" className="text-xs text-destructive">
            {errorMessage(chats.error)}
          </p>
        ) : list.length === 0 ? (
          <EmptyState
            icon={ChatCircleIcon}
            title="No chats yet"
            action={
              <Button size="sm" onClick={startNewChat}>
                <PlusIcon />
                New chat
              </Button>
            }
          >
            A chat is a thread with a teammate, on one of its computers.
          </EmptyState>
        ) : shown.length === 0 ? (
          <p className="py-8 text-center text-sm text-muted-foreground">
            {only === "waiting" ? "No thread needs you." : "No thread works."}
          </p>
        ) : (
          <ChatTable env={env} chats={shown} />
        )}
      </ScrollArea>
    </>
  )
}
