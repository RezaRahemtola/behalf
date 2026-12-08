import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { describe, expect, it } from 'vitest'
import App from './App'

function at(path: string) {
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )
}

describe('App shell', () => {
  it('renders the landing with the nav', () => {
    at('/')
    expect(screen.getByText(/You stay in control/)).toBeInTheDocument()
    for (const n of ['Grants', 'Approvals', 'Activity', 'Agents', 'Demo']) {
      expect(screen.getAllByRole('link', { name: n }).length).toBeGreaterThan(0)
    }
  })

  it('renders placeholder routes', () => {
    at('/grants/3')
    expect(screen.getByRole('heading', { name: 'Grants' })).toBeInTheDocument()
  })
})
