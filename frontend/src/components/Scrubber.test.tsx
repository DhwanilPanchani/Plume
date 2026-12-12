import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { Scrubber } from './Scrubber'

const props = { leads: [1, 3, 6, 12], lead: 3, validLabel: 'Tue, Aug 29, 15:00 UTC', playing: false }

describe('Scrubber', () => {
  it('is an ARIA slider with a readable value', () => {
    render(<Scrubber {...props} onChange={() => {}} onTogglePlay={() => {}} />)
    const s = screen.getByRole('slider')
    expect(s).toHaveAttribute('aria-valuenow', '3')
    expect(s).toHaveAttribute('aria-valuemin', '1')
    expect(s).toHaveAttribute('aria-valuemax', '12')
    expect(s.getAttribute('aria-valuetext')).toMatch(/3 hours ahead/)
  })
  it('arrow keys, Home and End move between the available leads and stop at the ends', async () => {
    const onChange = vi.fn()
    render(<Scrubber {...props} onChange={onChange} onTogglePlay={() => {}} />)
    screen.getByRole('slider').focus()
    await userEvent.keyboard('{ArrowRight}')
    expect(onChange).toHaveBeenLastCalledWith(6)
    await userEvent.keyboard('{ArrowLeft}')
    expect(onChange).toHaveBeenLastCalledWith(1)
    await userEvent.keyboard('{End}')
    expect(onChange).toHaveBeenLastCalledWith(12)
    await userEvent.keyboard('{Home}')
    expect(onChange).toHaveBeenLastCalledWith(1)
  })
  it('clicking a tick jumps to that lead; play toggles', async () => {
    const onChange = vi.fn()
    const onPlay = vi.fn()
    render(<Scrubber {...props} onChange={onChange} onTogglePlay={onPlay} />)
    await userEvent.click(screen.getByLabelText('12 hours ahead'))
    expect(onChange).toHaveBeenCalledWith(12)
    await userEvent.click(screen.getByRole('button', { name: /play through lead times/i }))
    expect(onPlay).toHaveBeenCalled()
  })
})
