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
import { useEffect, useId, useMemo } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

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
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'

import {
  SettingsForm,
  SettingsFormGrid,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import { safeNumberFieldProps } from '../utils/numeric-field'
import { HistoryLogCleanup } from './history-log-cleanup'
import { ServerLogFiles } from './server-log-files'

const logSettingsSchema = z.object({
  LogConsumeEnabled: z.boolean(),
  log_setting: z.object({
    user_export_enabled: z.boolean(),
    max_range_days: z.number().int().min(1),
    low_cache_archive_enabled: z.boolean(),
    // 后端同样允许 0 到 100，且要求严格小于；0 与小数命中率比较必须保留精度
    low_cache_archive_threshold_percent: z.number().min(0).max(100),
    low_cache_archive_min_input_tokens: z.number().int().min(0),
    // 后端上限 36500 天，与实际可表示的保留时间一致
    low_cache_archive_retention_days: z.number().int().min(1).max(36500),
    low_cache_archive_max_storage_mib: z.number().int().min(1),
    // 后端范围 0..20；0 关闭历史，不关闭本次正文采集
    low_cache_archive_history_count: z.number().int().min(0).max(20),
  }),
})

type LogSettingsFormValues = z.infer<typeof logSettingsSchema>

type LogSettingsSectionProps = {
  defaultValues: {
    LogConsumeEnabled: boolean
    'log_setting.user_export_enabled': boolean
    'log_setting.max_range_days': number
    'log_setting.low_cache_archive_enabled': boolean
    'log_setting.low_cache_archive_threshold_percent': number
    'log_setting.low_cache_archive_min_input_tokens': number
    'log_setting.low_cache_archive_retention_days': number
    'log_setting.low_cache_archive_max_storage_mib': number
    'log_setting.low_cache_archive_history_count': number
  }
}

export function LogSettingsSection(props: LogSettingsSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const recordingTitleId = useId()
  const searchTitleId = useId()
  const lowCacheTitleId = useId()
  const formDefaults = useMemo<LogSettingsFormValues>(
    () => ({
      LogConsumeEnabled: props.defaultValues.LogConsumeEnabled,
      log_setting: {
        user_export_enabled:
          props.defaultValues['log_setting.user_export_enabled'],
        max_range_days: props.defaultValues['log_setting.max_range_days'],
        low_cache_archive_enabled:
          props.defaultValues['log_setting.low_cache_archive_enabled'],
        low_cache_archive_threshold_percent:
          props.defaultValues[
            'log_setting.low_cache_archive_threshold_percent'
          ],
        low_cache_archive_min_input_tokens:
          props.defaultValues['log_setting.low_cache_archive_min_input_tokens'],
        low_cache_archive_retention_days:
          props.defaultValues['log_setting.low_cache_archive_retention_days'],
        low_cache_archive_max_storage_mib:
          props.defaultValues['log_setting.low_cache_archive_max_storage_mib'],
        low_cache_archive_history_count:
          props.defaultValues['log_setting.low_cache_archive_history_count'],
      },
    }),
    [props.defaultValues]
  )
  const form = useForm<LogSettingsFormValues>({
    resolver: zodResolver(logSettingsSchema),
    defaultValues: formDefaults,
  })

  useEffect(() => {
    form.reset(formDefaults)
  }, [formDefaults, form])

  const onSubmit = async (values: LogSettingsFormValues) => {
    const changes = [
      ['LogConsumeEnabled', values.LogConsumeEnabled],
      [
        'log_setting.user_export_enabled',
        values.log_setting.user_export_enabled,
      ],
      ['log_setting.max_range_days', values.log_setting.max_range_days],
      [
        'log_setting.low_cache_archive_enabled',
        values.log_setting.low_cache_archive_enabled,
      ],
      [
        'log_setting.low_cache_archive_threshold_percent',
        values.log_setting.low_cache_archive_threshold_percent,
      ],
      [
        'log_setting.low_cache_archive_min_input_tokens',
        values.log_setting.low_cache_archive_min_input_tokens,
      ],
      [
        'log_setting.low_cache_archive_retention_days',
        values.log_setting.low_cache_archive_retention_days,
      ],
      [
        'log_setting.low_cache_archive_max_storage_mib',
        values.log_setting.low_cache_archive_max_storage_mib,
      ],
      [
        'log_setting.low_cache_archive_history_count',
        values.log_setting.low_cache_archive_history_count,
      ],
    ] as const
    for (const [key, value] of changes) {
      if (value === props.defaultValues[key]) continue
      await updateOption.mutateAsync({ key, value })
    }
  }

  return (
    <SettingsSection title={t('Log Maintenance')} className='gap-6'>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={updateOption.isPending}
            saveLabel='Save log settings'
          />
          <div
            role='group'
            aria-labelledby={recordingTitleId}
            className='flex min-w-0 flex-col gap-4'
          >
            <h4 id={recordingTitleId} className='font-medium'>
              {t('Log recording')}
            </h4>
            <FormField
              control={form.control}
              name='LogConsumeEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Record quota usage')}</FormLabel>
                    <FormDescription>
                      {t(
                        'Track per-request consumption to power usage analytics. Keeping this on increases database writes.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                  <FormMessage />
                </SettingsSwitchItem>
              )}
            />
          </div>

          <Separator />

          <div
            role='group'
            aria-labelledby={searchTitleId}
            className='flex min-w-0 flex-col gap-4'
          >
            <h4 id={searchTitleId} className='font-medium'>
              {t('Log search and export')}
            </h4>
            <SettingsFormGrid>
              <FormField
                control={form.control}
                name='log_setting.user_export_enabled'
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{t('Allow users to export logs')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Users can download their own logs from the usage log page. Administrators can always export.'
                        )}
                      </FormDescription>
                    </SettingsSwitchContent>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                    <FormMessage />
                  </SettingsSwitchItem>
                )}
              />
              <FormField
                control={form.control}
                name='log_setting.max_range_days'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Longest log time range (days)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={1}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'The longest time range a user can view at once in the logs and on the dashboard, and the longest range any export can cover.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </SettingsFormGrid>
          </div>

          <Separator />

          <div
            role='group'
            aria-labelledby={lowCacheTitleId}
            className='flex min-w-0 flex-col gap-4'
          >
            <h4 id={lowCacheTitleId} className='font-medium'>
              {t('Low cache request sampling')}
            </h4>
            <SettingsFormGrid>
              <FormField
                control={form.control}
                name='log_setting.low_cache_archive_enabled'
                render={({ field }) => (
                  <SettingsSwitchItem>
                    <SettingsSwitchContent>
                      <FormLabel>{t('Sample request bodies')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Save the client request body and the final upstream request body of text generation requests whose cache hit rate is below the threshold, so the cache miss can be investigated later. Requests that are not sampled are still kept briefly for comparison.'
                        )}
                      </FormDescription>
                    </SettingsSwitchContent>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                    <FormMessage />
                  </SettingsSwitchItem>
                )}
              />
              <FormField
                control={form.control}
                name='log_setting.low_cache_archive_threshold_percent'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Cache hit threshold (%)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        max={100}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Only requests whose cache hit rate is strictly below this percentage are sampled.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='log_setting.low_cache_archive_min_input_tokens'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {t('Minimum complete input (tokens)')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Requests whose complete input is smaller than this are not sampled. Set 0 to sample every size.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='log_setting.low_cache_archive_retention_days'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Sample retention (days)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={1}
                        max={36500}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Saved request bodies are deleted once they are older than this many days.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='log_setting.low_cache_archive_max_storage_mib'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Sample storage limit (MiB)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={1}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Saved diagnosis packages may temporarily exceed this limit. The oldest UTC day is reclaimed first; when only today remains, the five oldest packages are reclaimed at a time until usage is no longer over the limit. A separate temporary buffer, capped at 128 MiB or this limit if smaller, keeps recent requests for comparison.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='log_setting.low_cache_archive_history_count'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Previous requests to keep')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        max={20}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Earlier requests of the same channel and final model kept for comparison, newest first. Defaults to 5; 0 turns history off while the current request bodies are still saved. Allowed range 0 to 20.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </SettingsFormGrid>
          </div>
        </SettingsForm>
      </Form>

      <Separator />

      <HistoryLogCleanup />

      <Separator />

      <ServerLogFiles />
    </SettingsSection>
  )
}
