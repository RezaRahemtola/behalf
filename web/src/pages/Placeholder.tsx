import { Link } from 'react-router'
import { PageHeader } from '../components/ui'

export function Placeholder({ title }: { title: string }) {
  return (
    <>
      <PageHeader title={title} />
      <p className="text-muted">
        No page here.{' '}
        <Link to="/grants" className="link">
          Grants
        </Link>
      </p>
    </>
  )
}
