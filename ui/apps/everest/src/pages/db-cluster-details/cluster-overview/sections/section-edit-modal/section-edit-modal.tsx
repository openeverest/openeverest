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

import { useCallback, useMemo, useState } from 'react';
import { enqueueSnackbar } from 'notistack';
import { FormDialog } from 'components/form-dialog/form-dialog';
import { UIGenerator } from 'components/ui-generator/ui-generator';
import { FormMode } from 'components/ui-generator/ui-generator.types';
import { buildSectionZodSchema } from 'components/ui-generator/utils/schema-builder';
import { extractInstanceValues } from 'components/ui-generator/utils/default-values/extract-instance-values';
import { withEmptyFormValues } from 'components/ui-generator/utils/field-codecs';
import { applyModeOverrides } from 'components/ui-generator/utils/preprocess/apply-mode-overrides';
import { mergeSectionEdit } from 'components/ui-generator/utils/postprocess/merge-section-edit';
import { deepMerge } from 'components/ui-generator/utils/object-path/object-path';
import {
  extractBadgeMappingsFromSections,
  stripBadgesFromData,
} from 'components/ui-generator/utils/badge-to-api/badge-to-api';
import { useUpdateDbInstanceWithConflictRetry } from 'hooks/api/db-instances/useUpdateDbInstance';
import { useStorageClassesList } from 'hooks/api/storage-classes/useStorageClasses';
import { useClusterName } from 'hooks/api/useClusterName';
import type { Instance } from 'shared-types/api.types';
import { rebaseEdits } from 'utils/rebase-edits/rebase-edits';
import { widgetRegistry } from 'pages/database-form/widget-registry';
import { buildSectionTargetFieldMap } from 'components/ui-generator/utils/component-renderer';
import { AuthorizationFormError } from 'components/form-dialog/authorization-form-error';
import { InstanceConflictAlert } from 'components/instance-conflict-alert';
import type { SectionEditModalProps } from './section-edit-modal.types';
import {
  applyRuntimeOverrides,
  getFieldLabels,
} from './section-edit-modal.utils';
import { Messages } from './section-edit-modal.messages';
import { INSTANCE_COMPONENT_API_DEFAULTS } from './section-edit-modal.constants';
import {
  getSectionEditValidationIssue,
  SectionEditValidationAlert,
  type SectionEditValidationIssue,
} from './section-edit-validation-alert';

const SectionEditModal = ({
  sectionKey,
  sections,
  instance: currentInstance,
  provider,
  namespace,
  onClose,
  onSuccess,
}: SectionEditModalProps) => {
  // The page keeps polling, while the fields keep the values they opened with.
  const [instance, setInstance] = useState(currentInstance);
  const [submitting, setSubmitting] = useState(false);
  const [submissionError, setSubmissionError] = useState<unknown>();
  const [validationIssue, setValidationIssue] =
    useState<SectionEditValidationIssue>();
  const clearValidationIssue = useCallback(
    () => setValidationIssue(undefined),
    []
  );
  const clusterName = useClusterName();
  const { data: storageClasses } = useStorageClassesList(clusterName);

  const editSections = useMemo(() => {
    const modeApplied = applyModeOverrides(sections, FormMode.Edit);
    return applyRuntimeOverrides(modeApplied, instance, storageClasses);
  }, [sections, instance, storageClasses]);

  const section = editSections[sectionKey];
  const authorizationFieldAliases = useMemo(
    () => buildSectionTargetFieldMap(editSections, [sectionKey]),
    [editSections, sectionKey]
  );
  const authorizationFieldPaths = useMemo(
    () => Array.from(new Set(Object.values(authorizationFieldAliases))),
    [authorizationFieldAliases]
  );

  const instanceValues = useMemo(
    () =>
      extractInstanceValues(
        editSections,
        instance as unknown as Record<string, unknown>,
        FormMode.Edit
      ),
    [editSections, instance]
  );

  // An edit shows the instance and no defaults, so nothing else gives a map
  // or a list the instance has no value for its empty row.
  const defaultValues = useMemo(
    () => withEmptyFormValues(instanceValues, editSections),
    [instanceValues, editSections]
  );

  // CEL compares the form with `original`, so both are read the same way
  // ("10240Mi" → 10, "500m" → 0.5). Legacy badgeToApi fields still read as
  // strings ("10"), hence the badge strip on top.
  const originalDataForCel = useMemo(
    () =>
      stripBadgesFromData(
        deepMerge(
          instance as unknown as Record<string, unknown>,
          defaultValues
        ),
        extractBadgeMappingsFromSections(editSections)
      ),
    [instance, defaultValues, editSections]
  );

  const { schema: zodSchema, celDependencyGroups } = useMemo(
    () =>
      buildSectionZodSchema(sectionKey, editSections, {
        formMode: FormMode.Edit,
        originalData: originalDataForCel,
      }),
    [sectionKey, editSections, originalDataForCel]
  );

  const { mutate } = useUpdateDbInstanceWithConflictRetry(instance, {
    onSuccess: () => {
      setSubmitting(false);
      enqueueSnackbar(Messages.onSuccess, { variant: 'success' });
      onSuccess();
      onClose();
    },
    onError: (error) => {
      setSubmitting(false);
      setSubmissionError(error);
    },
    suppressForbiddenNotifications: true,
    suppressInvalidNotifications: true,
    suppressConflictNotifications: true,
  });

  // Written with the sections the form was read and rendered with: a field
  // this mode hides isn't in the form, so it must not be rewritten.
  const withFormData = (formData: Record<string, unknown>): Instance => ({
    ...instance,
    spec: mergeSectionEdit({
      spec: instance.spec as unknown as Record<string, unknown>,
      formData,
      sections: editSections,
      sectionKey,
      apiDefaults: INSTANCE_COMPONENT_API_DEFAULTS,
    }) as Instance['spec'],
  });

  const handleSubmit = (formData: Record<string, unknown>) => {
    setSubmitting(true);
    setSubmissionError(undefined);
    clearValidationIssue();

    // The form writes every field of the section, some of them not as they are
    // stored, so what the user left alone is told by the form as it opened.
    const { rebased } = rebaseEdits({
      base: withFormData(defaultValues),
      edited: withFormData(formData),
      latest: instance,
    });
    mutate(rebased, {
      onError: (error) =>
        setValidationIssue(
          getSectionEditValidationIssue({
            error,
            instance,
            submittedSpec: rebased.spec,
            formData,
            sections: editSections,
            sectionKey,
            provider,
          })
        ),
    });
  };

  const handleLoadLatest = (latest: Instance) => {
    setSubmissionError(undefined);
    clearValidationIssue();
    setInstance(latest);
  };

  return (
    <FormDialog
      key={instance.metadata?.resourceVersion}
      isOpen
      closeModal={onClose}
      headerMessage={section?.label ?? sectionKey}
      schema={zodSchema}
      celDependencyGroups={celDependencyGroups}
      defaultValues={defaultValues}
      onSubmit={handleSubmit}
      submitMessage={Messages.submitMessage}
      size="XL"
      submitting={submitting}
    >
      {(methods) => (
        <>
          <AuthorizationFormError
            methods={methods}
            error={submissionError}
            fieldPaths={authorizationFieldPaths}
            fieldAliases={authorizationFieldAliases}
          />
          <SectionEditValidationAlert
            issue={validationIssue}
            onFormChange={clearValidationIssue}
          />
          <InstanceConflictAlert
            error={submissionError}
            getFieldLabels={(paths) => getFieldLabels(section, paths)}
            onLoadLatest={handleLoadLatest}
          />
          <UIGenerator
            sectionKey={sectionKey}
            sections={editSections}
            providerObject={provider}
            formMode={FormMode.Edit}
            namespace={namespace}
            widgetRegistry={widgetRegistry}
          />
        </>
      )}
    </FormDialog>
  );
};

export default SectionEditModal;
