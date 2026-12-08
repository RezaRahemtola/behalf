import { Card, PageHeader } from '../components/ui'

export function Placeholder({ title }: { title: string }) {
  return (
    <>
      <PageHeader title={title} />
      <Card className="text-sm text-muted">Coming soon.</Card>
    </>
  )
}
