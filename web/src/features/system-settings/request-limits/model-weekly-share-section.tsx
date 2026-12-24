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
import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useRef } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

const modelWeeklyShareSchema = z.object({
  ModelWeeklyShareEnabled: z.boolean(),
  ModelWeeklyShareWarnPercent: z
    .number()
    .int('Warn threshold must be an integer between 1 and 99')
    .min(1, 'Warn threshold must be an integer between 1 and 99')
    .max(99, 'Warn threshold must be an integer between 1 and 99'),
})

type ModelWeeklyShareFormValues = z.infer<typeof modelWeeklyShareSchema>

type ModelWeeklyShareSectionProps = {
  defaultValues: ModelWeeklyShareFormValues
  logConsumeEnabled: boolean
}

export function ModelWeeklyShareSection(props: ModelWeeklyShareSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const baselineRef = useRef(props.defaultValues)

  const form = useForm<ModelWeeklyShareFormValues>({
    resolver: zodResolver(modelWeeklyShareSchema),
    mode: 'onChange',
    defaultValues: props.defaultValues,
  })

  useEffect(() => {
    baselineRef.current = props.defaultValues
    form.reset(props.defaultValues)
  }, [props.defaultValues, form])

  const onSubmit = async (values: ModelWeeklyShareFormValues) => {
    const updates = (
      Object.keys(values) as Array<keyof ModelWeeklyShareFormValues>
    ).filter((key) => values[key] !== baselineRef.current[key])
    if (updates.length === 0) {
      toast.info(t('No changes to save'))
      return
    }
    for (const key of updates) {
      await updateOption.mutateAsync({ key, value: values[key] })
    }
    baselineRef.current = values
  }

  return (
    <SettingsSection title={t('Model Weekly Share')}>
      {!props.logConsumeEnabled && (
        <Alert variant='destructive'>
          <AlertTitle>
            {t('Usage logs are disabled, so weekly share limits will not take effect.')}
          </AlertTitle>
          <AlertDescription>
            {t('Turn on Log Consume in the log settings.')}
          </AlertDescription>
        </Alert>
      )}
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
            isSaveDisabled={!form.formState.isValid}
            saveLabel='Save weekly share limits'
          />
          <FormField
            control={form.control}
            name='ModelWeeklyShareEnabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable weekly model share limits')}</FormLabel>
                  <FormDescription>
                    {t(
                      "Limits how much of a user's active subscription quota one model may consume within a calendar week (Monday 00:00, server time). Requests over the cap are rejected and asked to switch models. Per-model caps are set in the Models page."
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />
          <FormField
            control={form.control}
            name='ModelWeeklyShareWarnPercent'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Warn threshold (% of cap)')}</FormLabel>
                <FormControl>
                  <Input
                    type='number'
                    min={1}
                    max={99}
                    step={1}
                    {...field}
                    onChange={(e) =>
                      field.onChange(Number(e.target.value) || 0)
                    }
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Reject the first tool-bearing request at or above this share of the model cap to remind the user to compact context.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
