import { Button, Card } from '../components/ui'

export function Landing() {
  return (
    <div className="mx-auto flex max-w-xl flex-col items-center pt-16 text-center">
      <h1 className="text-4xl font-semibold tracking-tight text-balance">
        Let your agent spend. <span className="text-accent">You stay in control.</span>
      </h1>
      <p className="mt-4 text-balance text-muted">
        Give an AI agent a budget with rules on-chain. Approve what matters, revoke any time.
      </p>
      <Card className="mt-10 w-full">
        <p className="mb-4 text-sm text-muted">Connect your Adena wallet to see your grants.</p>
        <Button disabled className="w-full">
          Connect Adena
        </Button>
      </Card>
    </div>
  )
}
