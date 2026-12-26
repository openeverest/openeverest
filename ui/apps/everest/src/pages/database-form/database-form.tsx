// everest
// Copyright (C) 2023 Percona LLC
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import { useEffect, useMemo, useRef, useState, useCallback } from 'react';
import { useLocation, useBlocker, useNavigate } from 'react-router-dom';
import { zodResolver } from '@hookform/resolvers/zod';
import { Stack } from '@mui/material';
import { useQueryClient } from '@tanstack/react-query';
import {
  FormProvider,
  Path,
  SubmitHandler,
  useForm,
  useWatch,
} from 'react-hook-form';
import { useCreateDbInstance } from 'hooks/api/db-instances/useCreateDbInstance';
import { DB_INSTANCES_QUERY_KEY } from 'hooks/api/db-instances/useDbInstanceList';
import { buildRestoreDataSource } from 'hooks/api/restores/restore-data-source';
import { useActiveBreakpoint } from 'hooks/utils/useActiveBreakpoint';
import { RestoreDataSourceInput } from 'shared-types/restores.types';
import { DbWizardType } from './database-form-schema';
import DatabaseFormCancelDialog from './database-form-cancel-dialog/index';
import DatabaseFormBody from './database-form-body';
import DatabaseFormSideDrawer from './database-form-side-drawer';
import { useInstancesForNamespaces, useNamespaces } from 'hooks';

import { FormMode } from 'components/ui-generator/ui-generator.types';
import { ZodType } from 'zod';
import { useDatabasePageDefaultValues } from './hooks/use-database-form-default-values';
import { useDatabasePageMode } from './hooks/use-database-page-mode';
import { useImportNavigationState } from './hooks/use-import-navigation-state';
import { useRestoreNavigationState } from './hooks/use-restore-navigation-state';
import { DatabaseFormProvider } from './database-form-context';
import { useSchema } from './hooks/use-schema';
import { useDbValidationSchema } from './hooks/use-db-validation-schema';
import { DbWizardFormFields } from 'consts';
import {
  BASE_STEP_ID,
  BACKUP_STEP_ID,
  MONITORING_STEP_ID,
} from './database-form-body/steps/constants';
import {
  useFormEngine,
  useStepNavigation,
  useErrorRouting,
  StepDefinition,
} from 'components/ui-generator/form-engine';
import { widgetRegistry } from './widget-registry';
import { DataSourcePrefetcher } from 'components/ui-generator/api-providers';
import { SecretNamespaceSync } from 'components/ui-generator/secret-field';
import { BaseInfoStep } from './database-form-body/steps/base-step/base-step';
import {
  BackupStep,
  BACKUP_SCHEDULES_FIELD,
  buildBackupSpecFromWizard,
  ensureStorageRegistered,
  WizardBackupSpec,
  WizardPitrMap,
} from './database-form-body/steps/backup-step';
import { FlattenedSchedule } from 'components/schedule-form-dialog/schedule-form-dialog-context/schedule-form-dialog-context.types';
import { useBackupClassesList } from 'hooks/api/backup-classes/useBackupClasses';
import { MONITORING_DESTINATIONS_FIELD } from 'components/monitoring-destinations-picker';
import {
  MonitoringStep,
  useMonitoringStep,
} from './database-form-body/steps/monitoring-step';
import { Messages as MonitoringStepMessages } from './database-form-body/steps/monitoring-step/monitoring-step.messages';
import { useClusterName } from 'hooks/api/useClusterName';
import { PluginFormSections } from './plugin-form-sections';
import { useSubmitPluginInstanceConfig } from 'hooks/api/plugins/useSubmitPluginInstanceConfig';
import { useDatabaseFormSync } from './hooks/use-database-form-sync';
import {
  PresetSelectionContext,
  usePresetSelection,
  buildPresetCreateArgs,
  getPresetAnnotations,
} from './preset-selection';
import { buildDatabaseFormAuthorizationError } from './authorization-error.utils';
import { focusAuthorizationField } from 'components/form-dialog/authorization-form-error/authorization-form-error.utils';
import {
  useServerFieldErrors,
  type ServerFieldError,
} from 'hooks/utils/useServerFieldErrors';

type UnknownRecord = Record<string, unknown>;

type ParsedBackupFormData = {
  schedules: FlattenedSchedule[];
  classRefName?: string;
  pitr?: WizardPitrMap;
};

const isRecord = (value: unknown): value is UnknownRecord =>
  typeof value === 'object' && value !== null;

const isFlattenedSchedule = (value: unknown): value is FlattenedSchedule => {
  if (!isRecord(value)) {
    return false;
  }

  const name = Reflect.get(value, 'name');
  const cron = Reflect.get(value, 'cron');
  const enabled = Reflect.get(value, 'enabled');
  const storageName = Reflect.get(value, 'storageName');
  const retention = Reflect.get(value, 'retention');
  const parameters = Reflect.get(value, 'parameters');

  const hasCoreFields =
    typeof name === 'string' &&
    typeof cron === 'string' &&
    typeof enabled === 'boolean' &&
    typeof storageName === 'string';

  const hasOptionalFields =
    (retention === undefined || isRecord(retention)) &&
    (parameters === undefined || isRecord(parameters));

  return hasCoreFields && hasOptionalFields;
};

const parseWizardPitrMap = (value: unknown): WizardPitrMap | undefined => {
  if (!isRecord(value)) {
    return undefined;
  }

  const pitrMap: WizardPitrMap = {};

  for (const [storageName, config] of Object.entries(value)) {
    if (!isRecord(config)) {
      continue;
    }

    const enabled = Reflect.get(config, 'enabled');
    const parameters = Reflect.get(config, 'parameters');

    if (typeof enabled !== 'boolean') {
      continue;
    }

    pitrMap[storageName] = {
      enabled,
      ...(isRecord(parameters) ? { parameters } : {}),
    };
  }

  return pitrMap;
};

const parseBackupFormData = (
  value: unknown
): ParsedBackupFormData | undefined => {
  if (!isRecord(value)) {
    return undefined;
  }

  const schedulesRaw = Reflect.get(value, 'schedules');
  const schedules = Array.isArray(schedulesRaw)
    ? schedulesRaw.filter(isFlattenedSchedule)
    : undefined;

  if (!schedules) {
    return undefined;
  }

  const classRef = Reflect.get(value, 'classRef');
  const classRefName = isRecord(classRef)
    ? Reflect.get(classRef, 'name')
    : undefined;

  return {
    schedules,
    classRefName: typeof classRefName === 'string' ? classRefName : undefined,
    pitr: parseWizardPitrMap(Reflect.get(value, 'pitr')),
  };
};

export const DatabasePage = () => {
  const latestDataRef = useRef<UnknownRecord | null>(null);
  const [formSubmitted, setFormSubmitted] = useState(false);
  const [authorizationErrors, setAuthorizationErrors] = useState<string[]>([]);
  const [authorizationFocusField, setAuthorizationFocusField] =
    useState<Path<DbWizardType>>();

  const { mutate: createInstance, isPending: isCreating } = useCreateDbInstance(
    { suppressForbiddenNotifications: true }
  );
  const { mutate: submitPluginConfig } = useSubmitPluginInstanceConfig();
  const pluginConfigsRef = useRef<Record<string, Record<string, unknown>>>({});

  const handlePluginConfigChange = useCallback(
    (pluginName: string, config: Record<string, unknown>) => {
      pluginConfigsRef.current[pluginName] = config;
    },
    []
  );
  const location = useLocation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();

  const { isDesktop } = useActiveBreakpoint();
  const mode = useDatabasePageMode();
  const { restoreDataSource } = useRestoreNavigationState();
  const importNavigation = useImportNavigationState();

  // ── Schema & topology
  const {
    uiSchema,
    topologies,
    hasMultipleTopologies,
    defaultTopology,
    resolvedProvider,
  } = useSchema();
  const providerObject = location.state?.selectedDbProvider ?? resolvedProvider;

  // ── Backup classes (determines if backup step is shown)
  const clusterName = useClusterName();
  const { data: backupClasses = [] } = useBackupClassesList(clusterName);
  const hasBackupStep = backupClasses.length > 0;

  // ── Page-level defaults (merges schema defaults + wizard-specific ones)
  const { defaultValues, dbClusterRequestStatus, dbClusterData } =
    useDatabasePageDefaultValues(
      mode,
      uiSchema,
      defaultTopology,
      hasBackupStep,
      providerObject
    );
  const loadingClusterValues = !defaultValues;

  // ── Data queries ─────────────────────────────────────────────────────────
  const { data: namespaces = [] } = useNamespaces({
    refetchInterval: 10 * 1000,
  });
  const dbInstancesResults = useInstancesForNamespaces(
    namespaces.map((ns) => ({ namespace: ns }))
  );
  const dbInstancesList = useMemo(
    () =>
      Object.values(dbInstancesResults)
        .map((item) => item.queryResult.data)
        .flat()
        .filter((instance): instance is NonNullable<typeof instance> =>
          Boolean(instance)
        )
        .flatMap((instance) => {
          const name = instance.metadata?.name;
          const namespace = instance.metadata?.namespace;

          return name && namespace ? [{ name, namespace }] : [];
        }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [JSON.stringify(dbInstancesResults)]
  );

  // ── React Hook Form ──────────────────────────────────────────────────────
  const validationSchemaRef = useRef<ZodType<DbWizardType> | null>(null);

  const methods = useForm<DbWizardType>({
    mode: 'onChange',
    resolver: (data, context, options) => {
      if (!validationSchemaRef.current) {
        return { values: data, errors: {} };
      }
      return zodResolver(validationSchemaRef.current, undefined, {
        mode: 'sync',
      })(data, context, options);
    },
    defaultValues,
  });

  const {
    reset,
    formState: { isDirty, errors, defaultValues: filledValues },
    clearErrors,
    handleSubmit,
    trigger,
    control,
    getValues,
    getFieldState,
    setValue,
  } = methods;
  const authorizationFieldErrors = useServerFieldErrors(methods);

  const selectedTopology = useWatch({
    control,
    name: DbWizardFormFields.topology,
  });

  const selectedNamespace = useWatch({
    control,
    name: DbWizardFormFields.k8sNamespace,
  });
  const defaultNamespace = namespaces[0];
  // useDatabaseFormSync writes the default into the form right after mount;
  // for that first render the wizard already works in it.
  const namespace = selectedNamespace || defaultNamespace;

  const selectedProvider = useWatch({
    control,
    name: DbWizardFormFields.provider,
  });

  const selectedPresetId = useWatch({
    control,
    name: DbWizardFormFields.presetId,
  });

  // Presets are offered only for a new instance, so restore and import
  // request none.
  const presetProvider =
    mode === FormMode.New && typeof selectedProvider === 'string'
      ? selectedProvider
      : undefined;
  const presetSelection = usePresetSelection(
    clusterName,
    presetProvider,
    namespace || '',
    typeof selectedPresetId === 'string' ? selectedPresetId : ''
  );
  const presetSelected = presetSelection.status !== 'none';

  // ── Monitoring step (shown when a class is compatible with the provider)
  const monitoringStep = useMonitoringStep(
    namespace || '',
    typeof selectedProvider === 'string'
      ? selectedProvider
      : (providerObject?.metadata?.name ?? '')
  );
  const { hasMonitoringStep } = monitoringStep;

  // Single owner of programmatic form writes: default the namespace, populate
  // from the picked preset (and revert on clear) and fill in the topology's
  // default preset or schema defaults. Must stay below the useWatch calls above.
  const presetFormState = useDatabaseFormSync({
    mode,
    uiSchema,
    defaultValues: defaultValues ?? {},
    filledValues,
    defaultTopology,
    selectedTopology,
    defaultNamespace,
    namespace: namespace || '',
    provider: presetProvider ?? '',
    preset: {
      presets: presetSelection.presets,
      selectedPreset: presetSelection.selectedPreset,
      presetId: presetSelection.presetId,
      status: presetSelection.status,
    },
    reset,
    getValues,
    getFieldState,
    setValue,
  });
  const { basePreset } = presetFormState;
  const presetSelectionContext = useMemo(
    () => ({ ...presetSelection, ...presetFormState }),
    [presetSelection, presetFormState]
  );

  // Static step definitions
  const staticSteps = useMemo((): StepDefinition[] => {
    const steps: StepDefinition[] = [
      {
        id: BASE_STEP_ID,
        label: 'Basic Info',
        component: BaseInfoStep,
        fields: [
          DbWizardFormFields.dbName,
          DbWizardFormFields.provider,
          DbWizardFormFields.k8sNamespace,
          DbWizardFormFields.topology,
        ],
      },
    ];
    if (hasBackupStep) {
      steps.push({
        id: BACKUP_STEP_ID,
        label: 'Backups',
        component: BackupStep,
        fields: [BACKUP_SCHEDULES_FIELD],
      });
    }
    if (hasMonitoringStep) {
      steps.push({
        id: MONITORING_STEP_ID,
        label: MonitoringStepMessages.title,
        component: MonitoringStep,
        fields: [MONITORING_DESTINATIONS_FIELD],
      });
    }
    return steps;
  }, [hasBackupStep, hasMonitoringStep]);

  const engine = useFormEngine({
    uiSchema,
    selectedTopology,
    staticSteps,
    providerObject,
    namespace,
    formMode: mode,
    widgetRegistry,
    originalData: mode === FormMode.Restore ? dbClusterData : undefined,
  });

  // Navigation
  const nav = useStepNavigation(engine.steps, BASE_STEP_ID);

  const handleNext = () => nav.next();
  const handleBack = () => nav.back();
  const handleSectionEdit = (stepId: string) => nav.goTo(stepId);

  const handleAuthorizationError = (error: unknown) => {
    const mapped = buildDatabaseFormAuthorizationError(
      error,
      Object.keys(engine.targetToFieldMap)
    );
    if (!mapped) {
      return;
    }

    setAuthorizationErrors(mapped.messages);
    const isRenderedField = (
      candidate: string
    ): candidate is Path<DbWizardType> => candidate in engine.fieldToStepMap;
    const renderedFieldErrors: Array<ServerFieldError<DbWizardType>> = [];
    mapped.fieldErrors.forEach(({ field, message }) => {
      const registeredField = engine.targetToFieldMap[field] ?? field;
      if (isRenderedField(registeredField)) {
        renderedFieldErrors.push({ field: registeredField, message });
      }
    });
    authorizationFieldErrors.show(renderedFieldErrors);
    const firstRegisteredField = renderedFieldErrors[0]?.field;

    const errorStepIds = mapped.fieldErrors
      .map(({ field }) => engine.fieldToStepMap[field])
      .filter((stepId): stepId is string => Boolean(stepId));
    if (errorStepIds[0]) {
      nav.goTo(errorStepIds[0]);
    }
    setAuthorizationFocusField(firstRegisteredField);
  };

  useEffect(() => {
    if (
      authorizationFocusField === undefined ||
      engine.fieldToStepMap[authorizationFocusField] !== nav.activeStepId
    ) {
      return;
    }
    const frame = focusAuthorizationField(
      authorizationFocusField,
      methods.setFocus,
      () => setAuthorizationFocusField(undefined)
    );
    return () => cancelAnimationFrame(frame);
  }, [
    authorizationFocusField,
    engine.fieldToStepMap,
    methods.setFocus,
    nav.activeStepId,
  ]);

  // Error step routing
  const validStepIds = useMemo(
    () => new Set(engine.steps.map((s) => s.id)),
    [engine.steps]
  );
  const stepsWithErrors = useErrorRouting(
    errors,
    engine.fieldToStepMap,
    validStepIds
  );

  // Validation
  const validationSchema = useDbValidationSchema(
    dbInstancesList,
    engine.zodSchema,
    monitoringStep.parametersSchema,
    topologies
  ) as unknown as ZodType<DbWizardType>;

  useEffect(() => {
    validationSchemaRef.current = validationSchema;
  }, [validationSchema]);

  // Revalidate after validation schema changes, defaults finish loading or a
  // default preset fills the form.
  // Runs after useDatabaseFormSync (called above) so its reset() lands first.
  useEffect(() => {
    if (validationSchemaRef.current && !loadingClusterValues) {
      trigger();
    }
  }, [validationSchema, loadingClusterValues, basePreset, trigger]);

  // Revalidate on step change
  useEffect(() => {
    trigger();
  }, [nav.activeStepId, trigger]);

  // Restore mode defaults — force reset when source instance data arrives.
  // We track whether the "real" (instance-backed) defaults have been applied,
  // and skip the isDirty guard the first time they arrive.
  const restoreDefaultsApplied = useRef(false);
  useEffect(() => {
    if (mode !== FormMode.Restore) return;
    if (dbClusterRequestStatus !== 'success') return;
    if (restoreDefaultsApplied.current && isDirty) return;
    restoreDefaultsApplied.current = true;
    reset(defaultValues);
  }, [defaultValues, isDirty, reset, mode, dbClusterRequestStatus]);

  // Route guards
  useEffect(() => {
    if (!location.state) navigate('/');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (formSubmitted) navigate('/instances');
  }, [formSubmitted, navigate]);

  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      isDirty &&
      !formSubmitted &&
      !isCreating &&
      currentLocation.pathname !== nextLocation.pathname
  );

  const onSubmit: SubmitHandler<DbWizardType> = (data) => {
    clearErrors();
    authorizationFieldErrors.clear();
    setAuthorizationErrors([]);
    setAuthorizationFocusField(undefined);
    // Preset mode: create straight from the selected preset spec (one-click),
    // bypassing the wizard's field-by-field spec build. Never fall through to a
    // manual create while a preset is picked but its spec is not yet loaded.
    if (mode === FormMode.New && presetSelected) {
      if (!presetSelection.selectedPreset) {
        return;
      }
      createInstance(
        buildPresetCreateArgs({
          selectedPreset: presetSelection.selectedPreset,
          provider:
            typeof selectedProvider === 'string' ? selectedProvider : '',
          dbName: data.dbName,
          k8sNamespace: data.k8sNamespace ?? '',
        }),
        {
          onError: handleAuthorizationError,
          onSuccess: () => {
            queryClient.invalidateQueries({
              queryKey: [DB_INSTANCES_QUERY_KEY],
            });
            setFormSubmitted(true);
          },
        }
      );
      return;
    }

    const postProcessedData = engine.postprocess(data);

    // Transform flat backup schedules into nested storages structure
    const formData = postProcessedData;
    const backupFormData = parseBackupFormData(Reflect.get(formData, 'backup'));
    let backupSpecForSubmit: WizardBackupSpec | undefined;
    if (backupFormData) {
      const backupSpec = buildBackupSpecFromWizard(
        backupFormData.schedules,
        backupFormData.classRefName,
        backupFormData.pitr
      );
      backupSpecForSubmit = backupSpec;
      if (backupSpec) {
        Reflect.set(formData, 'backup', backupSpec);
      } else {
        Reflect.deleteProperty(formData, 'backup');
      }
    }

    monitoringStep.writeEntries(formData);

    latestDataRef.current = postProcessedData;

    // Seed the new instance from the source in a single atomic create: the
    // operator runs the restore from spec.dataSource (it creates the seeding
    // Restore CR itself), so there is no second request to orchestrate here.
    const seedFrom = (source: RestoreDataSourceInput) => {
      Reflect.set(formData, 'dataSource', buildRestoreDataSource(source));
      // The seeding storage (where the operator reads the source) must be
      // registered on the new instance regardless of the user's schedule
      // choices, or the restore stalls waiting for it.
      Reflect.set(
        formData,
        'backup',
        ensureStorageRegistered(
          backupSpecForSubmit,
          source.storageName,
          backupFormData?.classRefName
        )
      );
    };

    // An import creates a new instance, seeded from the chosen backup.
    if (mode === FormMode.Import) {
      if (!importNavigation) return;
      seedFrom(importNavigation.importSource.dataSource);
    }

    if (mode === FormMode.New || mode === FormMode.Import) {
      createInstance(
        {
          formValue: postProcessedData,
          // Named even when the user changed its values, as the CLI does.
          annotations: basePreset
            ? getPresetAnnotations(basePreset)
            : undefined,
        },
        {
          onError: handleAuthorizationError,
          onSuccess: () => {
            // Submit plugin configs for each plugin that provided config.
            const instanceName = data.dbName || '';
            const ns = data.k8sNamespace || '';
            for (const [pluginName, config] of Object.entries(
              pluginConfigsRef.current
            )) {
              if (Object.keys(config).length > 0) {
                submitPluginConfig({
                  pluginName,
                  instanceName,
                  namespace: ns,
                  config,
                });
              }
            }
            // mark the instances list stale so the databases page
            // (which mounts right after we navigate) renders the
            // freshly created row instead of the stale, pre-create cache.
            queryClient.invalidateQueries({
              queryKey: [DB_INSTANCES_QUERY_KEY],
            });
            setFormSubmitted(true);
          },
        }
      );
    } else if (mode === FormMode.Restore) {
      if (!restoreDataSource) return;
      seedFrom(restoreDataSource);
      createInstance(
        { formValue: postProcessedData },
        {
          onError: handleAuthorizationError,
          onSuccess: () => {
            setFormSubmitted(true);
          },
        }
      );
    }
  };

  // ── Render ───────────────────────────────────────────────────────────────
  if (!uiSchema || (mode === FormMode.Restore && topologies.length === 0)) {
    return null;
  }

  return (
    <DatabaseFormProvider
      value={{
        uiSchema,
        topologies,
        hasMultipleTopologies,
        defaultTopology,
        sections: engine.sections,
        sectionsOrder: engine.sectionsOrder,
        providerObject,
        hasBackupStep,
        hasMonitoringStep,
      }}
    >
      <Stack direction={isDesktop ? 'row' : 'column'}>
        <FormProvider {...methods}>
          <PresetSelectionContext.Provider value={presetSelectionContext}>
            {/* A selected preset owns the values: its spec is sent verbatim, so
                auto-selected options would only mislead the preview. Keyed by
                the default preset, so the options the preset leaves open are
                selected again after it fills the form. */}
            <DataSourcePrefetcher
              key={basePreset?.id ?? ''}
              sections={engine.sections}
              namespace={namespace}
              autoSelect={!presetSelected}
            />
            {/* Restore fixes the namespace, and a selected preset owns the values. */}
            {mode === FormMode.New && !presetSelected && (
              <SecretNamespaceSync
                sections={engine.sections}
                namespace={namespace}
                provider={providerObject?.metadata?.name}
              />
            )}
            <DatabaseFormBody
              steps={engine.steps}
              activeStep={nav.activeStepIndex}
              isSubmitting={isCreating}
              hasErrors={stepsWithErrors.length > 0}
              authorizationErrors={authorizationErrors}
              presetSelected={presetSelected}
              presetPending={
                presetSelected
                  ? presetSelection.status !== 'ready'
                  : presetSelection.isLoadingClusterPresets
              }
              onSubmit={handleSubmit(onSubmit)}
              onCancel={() => navigate('/instances')}
              handleNextStep={handleNext}
              handlePreviousStep={handleBack}
            />
            {/* TODO(presets, temporary): hiding plugin sections while a preset
                is selected is a Phase-1 stopgap. Plugins are a separate data
                plane the preset can't populate, so a preset + plugin config
                deploy isn't supported yet. Revisit once presets×plugins is
                designed (SDK/BE work) so plugin config can co-exist with a
                preset instead of being hidden. */}
            {nav.activeStepIndex === 0 && !presetSelected && (
              <PluginFormSections
                formValues={methods.getValues() as Record<string, unknown>}
                namespace={namespace || ''}
                engineType={providerObject?.name}
                isCreate={true}
                onPluginConfigChange={handlePluginConfigChange}
              />
            )}
            <DatabaseFormSideDrawer
              disabled={loadingClusterValues || presetSelected}
              activeStepId={nav.activeStepId}
              handleSectionEdit={handleSectionEdit}
              stepsWithErrors={stepsWithErrors}
            />
          </PresetSelectionContext.Provider>
        </FormProvider>
      </Stack>
      <DatabaseFormCancelDialog
        open={blocker.state === 'blocked'}
        onClose={() => blocker.state === 'blocked' && blocker.reset()}
        onConfirm={() => blocker.state === 'blocked' && blocker.proceed()}
      />
    </DatabaseFormProvider>
  );
};
