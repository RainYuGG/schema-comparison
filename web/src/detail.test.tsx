import { fireEvent, render, screen } from '@testing-library/react'
import { it, expect } from 'vitest'
import { VersionCard, formatValue } from './Detail'

it('shows the actual mapped owner and lets reviewers unfold a long peer list', () => {
  const sites = Array.from({ length: 40 }, (_, i) => ({ peer: 'F' + i, owner: 'F' + i + 'SAR' }))
  render(
    <VersionCard
      index={0}
      version={{ definition: { DATA_TYPE: 'VARCHAR2', LENGTH: '20', CHAR_USED: 'C' }, sites }}
      changed={['LENGTH']}
    />,
  )
  expect(screen.getByText('VARCHAR2(20 CHAR)')).toBeTruthy()
  expect(screen.queryByText('F39SAR')).toBeNull()
  fireEvent.click(screen.getByRole('button'))
  expect(screen.getByText('F39SAR')).toBeTruthy()
})

it('keeps scale zero, SQL whitespace and missing fields distinct', () => {
  expect(formatValue({ DATA_TYPE: 'NUMBER', PRECISION: '10', SCALE: '0' })).toBe('NUMBER(10, 0)')
  expect(formatValue({ DEFAULT: "'a  b'" })).toContain("'a  b'")
})
