/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import i18next from 'i18next'
import { beforeAll, beforeEach, describe, expect, test, vi } from 'vitest'

import { updateSystemOption } from '../../api'
import { SettingsPageProvider } from '../../components/settings-page-context'
import { ModelWeeklyShareSection } from '../model-weekly-share-section'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return { ...actual, updateSystemOption: vi.fn() }
})

const updateOptionMock = vi.mocked(updateSystemOption)

type SectionDefaults = {
  ModelWeeklyShareEnabled: boolean
  ModelWeeklyShareWarnPercent: number
}

const baseDefaults: SectionDefaults = {
  ModelWeeklyShareEnabled: false,
  ModelWeeklyShareWarnPercent: 80,
}

function renderSection(
  defaultValues: SectionDefaults,
  logConsumeEnabled = true
) {
  const queryClient = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  const actionsContainer = document.createElement('div')
  document.body.appendChild(actionsContainer)
  const utils = render(
    <QueryClientProvider client={queryClient}>
      <SettingsPageProvider
        actionsContainer={actionsContainer}
        titleStatusContainer={null}
      >
        <ModelWeeklyShareSection
          defaultValues={defaultValues}
          logConsumeEnabled={logConsumeEnabled}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  return { ...utils, queryClient, actionsContainer }
}

describe('model weekly share section', () => {
  beforeAll(() => {
    i18next.addResourceBundle('en', 'translation', {
      'Model Weekly Share': 'Model Weekly Share',
      'Enable weekly model share limits': 'Enable weekly model share limits',
      'Warn threshold (% of cap)': 'Warn threshold (% of cap)',
      'Save weekly share limits': 'Save weekly share limits',
      'Usage logs are disabled, so weekly share limits will not take effect.':
        'Usage logs are disabled, so weekly share limits will not take effect.',
      'Turn on Log Consume in the log settings.':
        'Turn on Log Consume in the log settings.',
    })
  })

  beforeEach(() => {
    updateOptionMock.mockReset()
    updateOptionMock.mockResolvedValue({ success: true } as never)
  })

  test('renders the switch and warn threshold from defaults', () => {
    renderSection({
      ModelWeeklyShareEnabled: true,
      ModelWeeklyShareWarnPercent: 70,
    })
    expect(
      screen.getByRole('switch', { name: 'Enable weekly model share limits' })
    ).toBeChecked()
    expect(
      screen.getByRole('spinbutton', { name: 'Warn threshold (% of cap)' })
    ).toHaveValue(70)
  })

  test('shows the warning when usage logs are disabled', () => {
    renderSection(baseDefaults, false)
    expect(
      screen.getByText(
        'Usage logs are disabled, so weekly share limits will not take effect.'
      )
    ).toBeVisible()
  })

  test('hides the warning when usage logs are enabled', () => {
    renderSection(baseDefaults, true)
    expect(
      screen.queryByText(
        'Usage logs are disabled, so weekly share limits will not take effect.'
      )
    ).not.toBeInTheDocument()
  })

  test('marks the form invalid when the warn threshold is out of range', async () => {
    renderSection(baseDefaults)
    const input = screen.getByRole('spinbutton', {
      name: 'Warn threshold (% of cap)',
    })
    fireEvent.change(input, { target: { value: '100' } })
    await waitFor(() => expect(input).toHaveAttribute('aria-invalid', 'true'))
    expect(
      screen.getByRole('button', { name: 'Save weekly share limits' })
    ).toBeDisabled()
  })

  test('saves only changed keys', async () => {
    renderSection(baseDefaults)
    fireEvent.click(
      screen.getByRole('switch', { name: 'Enable weekly model share limits' })
    )
    fireEvent.change(
      screen.getByRole('spinbutton', { name: 'Warn threshold (% of cap)' }),
      { target: { value: '70' } }
    )
    const saveButton = screen.getByRole('button', {
      name: 'Save weekly share limits',
    })
    await waitFor(() => expect(saveButton).toBeEnabled())
    fireEvent.click(saveButton)
    await waitFor(() => expect(updateOptionMock).toHaveBeenCalledTimes(2))
    expect(updateOptionMock).toHaveBeenCalledWith({
      key: 'ModelWeeklyShareEnabled',
      value: true,
    })
    expect(updateOptionMock).toHaveBeenCalledWith({
      key: 'ModelWeeklyShareWarnPercent',
      value: 70,
    })
  })
})
