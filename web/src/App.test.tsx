import { cleanup, render, screen, within } from '@testing-library/react'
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
  it('renders the landing with its own nav, not the app sidebar', () => {
    at('/')
    expect(screen.getByRole('heading', { level: 1, name: 'Give your agent a warrant, not a wallet.' })).toBeInTheDocument()
    const site = screen.getByRole('navigation', { name: 'Site' })
    for (const n of ['Demo', 'Agents', 'GitHub']) expect(within(site).getByRole('link', { name: n })).toBeInTheDocument()
    expect(screen.queryByRole('navigation', { name: 'Main' })).toBeNull()
    expect(screen.getAllByRole('link', { name: 'Open the demo' })[0]).toHaveAttribute('href', '/demo')
    expect(screen.getByRole('heading', { name: 'What the realm enforces' })).toBeInTheDocument()
  })

  it('renders the app pages in the shell', () => {
    at('/agents')
    for (const n of ['Grants', 'Approvals', 'Activity', 'Agents', 'Demo']) {
      expect(screen.getAllByRole('link', { name: n }).length).toBeGreaterThan(0)
    }
  })

  it('renders placeholder routes', () => {
    at('/approvals/1.p.1')
    expect(screen.getByRole('heading', { name: 'Approvals' })).toBeInTheDocument()
  })

  it('routes the grant pages', () => {
    at('/grants')
    expect(screen.getByRole('heading', { name: 'Grants' })).toBeInTheDocument()
    cleanup()
    at('/grants/new')
    expect(screen.getByRole('heading', { name: 'New grant' })).toBeInTheDocument()
  })
})
