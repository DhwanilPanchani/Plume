import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { ErrorState, LoadingState, NoSitesState } from './States'

describe('states', () => {
  it('unreachable API: says so, tells how to start it, and offers retry', async () => {
    const retry = vi.fn()
    render(<ErrorState error={new ApiError('unreachable', 'x')} onRetry={retry} />)
    expect(screen.getByRole('alert')).toHaveTextContent(/Can’t reach the Plume API/)
    expect(screen.getByRole('alert')).toHaveTextContent(/bin\/api serve/)
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(retry).toHaveBeenCalled()
  })
  it('rejected key points at .env.local without echoing any key', () => {
    render(<ErrorState error={new ApiError('unauthorized', 'invalid or revoked API key', 401)} onRetry={() => {}} />)
    expect(screen.getByRole('alert')).toHaveTextContent(/PLUME_API_KEY/)
    expect(screen.getByRole('alert')).toHaveTextContent(/invalid or revoked API key/)
  })
  it('no sites: explains how to add one', () => {
    render(<NoSitesState />)
    expect(screen.getByText(/No sites yet for this tenant/)).toBeInTheDocument()
    expect(screen.getByText(/v1\/sites/)).toBeInTheDocument()
  })
  it('loading announces itself politely', () => {
    render(<LoadingState />)
    expect(screen.getByRole('status')).toHaveTextContent(/Loading forecasts/)
  })
})
