import { createFileRoute } from "@tanstack/react-router"
import { ChatCircleIcon, PlusIcon } from "@phosphor-icons/react"
import { ChatTable } from "@/components/chat/chat-table"
import { OfflineOff } from "@/components/offline"
import { PageHeader } from "@/components/page-header"
import { Button } from "@/components/ui/button"
import { EmptyState } from "@/components/empty-state"
import { ScrollArea } from "@/components/ui/scroll-area"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import { useStartNewChat } from "@/lib/new-chat"

export const Route = createFileRoute("/e/$env/chats/")({
  component: ChatsPage,
})

function ChatsPage() {
  const { env } = Route.useParams()
  const chats = $api.useQuery("get", "/api/environments/{env}/chats", {
    params: { path: { env } },
  })
  const list = chats.data ?? []
  const startNewChat = useStartNewChat(env)

  return (
    <>
      <PageHeader>
        <h1 className="text-sm font-medium">Chats</h1>
        {/* While there are none, the empty list has the one button. */}
        {list.length > 0 && (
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
      <ScrollArea
        className="min-h-0 flex-1"
        viewportClassName="flex flex-col gap-4 p-4"
      >
        <p className="max-w-3xl text-xs/relaxed text-muted-foreground">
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
        ) : (
          <ChatTable env={env} chats={list} />
        )}
      </ScrollArea>
    </>
  )
}
