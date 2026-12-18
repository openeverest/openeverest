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

import { useMemo, useState } from 'react';
import { Stack } from '@mui/material';
import { EditIconButton, OverviewCard } from '@percona/ui-lib';
import { useMonitoringClassesForProvider } from 'hooks/api/monitoring-classes';
import { useOperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import { useOperationReviewPreflight } from 'hooks/api/self-access-reviews/useOperationReviewPreflight';
import { useClusterName } from 'hooks/api/useClusterName';
import { MonitoringClass } from 'shared-types/monitoring-destinations.types';
import OverviewSection from '../../overview-section';
import OverviewSectionRow from '../../overview-section-row';
import { MonitoringEditModal } from '../monitoring-edit-modal/monitoring-edit-modal';
import { Messages } from './monitoring-card.messages';
import { MonitoringCardProps } from './monitoring-card.types';
import { getMonitoringOverview } from './monitoring-card.utils';
import { ReadyStatus } from './ready-status/ready-status';

const NO_CLASSES: MonitoringClass[] = [];

// Shown when the provider can be monitored or the Instance already is.
export const MonitoringCard = ({
  instance,
  namespace,
  editable,
}: MonitoringCardProps) => {
  const [editing, setEditing] = useState(false);
  const { data: classes = NO_CLASSES } = useMonitoringClassesForProvider(
    instance.spec?.providerRef.name ?? ''
  );
  const cluster = useClusterName();
  const instanceName = instance.metadata?.name;
  const updateReview = useOperationReview(
    {
      operation: 'updateInstance',
      params: { cluster, namespace, instance: instanceName },
    },
    { enabled: Boolean(instanceName) }
  );
  const canUpdate = updateReview.canOpenForm;
  const { preflight, isPreflighting } =
    useOperationReviewPreflight(updateReview);
  const { ready, entries } = useMemo(
    () => getMonitoringOverview(instance),
    [instance]
  );

  if (classes.length === 0 && entries.length === 0) {
    return null;
  }

  return (
    <>
      <OverviewCard
        dataTestId="monitoring-details"
        cardHeaderProps={{
          title: Messages.title,
          action:
            editable &&
            canUpdate &&
            (classes.length > 0 || entries.length > 0) ? (
              <EditIconButton
                dataTestId="monitoring-edit-button"
                onClick={() =>
                  preflight((freshReview) => {
                    if (freshReview.canOpenForm) {
                      setEditing(true);
                    }
                  })
                }
                label={Messages.edit}
                disabled={isPreflighting}
              />
            ) : undefined,
        }}
      >
        <Stack sx={{ gap: 3 }}>
          {entries.length === 0 ? (
            <OverviewSection dataTestId="monitoring">
              <OverviewSectionRow
                label={Messages.destinations}
                content={Messages.notConfigured}
              />
            </OverviewSection>
          ) : (
            <>
              {ready && (
                <OverviewSection dataTestId="monitoring-ready">
                  <OverviewSectionRow
                    label={Messages.status}
                    content={<ReadyStatus status={ready} />}
                  />
                </OverviewSection>
              )}
              {entries.map((entry) => (
                <OverviewSection
                  key={entry.name}
                  title={entry.destination}
                  dataTestId={`monitoring-${entry.name}`}
                >
                  <OverviewSectionRow
                    label={Messages.status}
                    content={<ReadyStatus status={entry.ready} />}
                  />
                  {entry.mode && (
                    <OverviewSectionRow
                      label={Messages.mode}
                      content={Messages.modes[entry.mode]}
                    />
                  )}
                  {entry.details && (
                    <OverviewSectionRow
                      label={Messages.details}
                      content={entry.details}
                    />
                  )}
                </OverviewSection>
              ))}
            </>
          )}
        </Stack>
      </OverviewCard>
      {editing && (
        <MonitoringEditModal
          instance={instance}
          namespace={namespace}
          onClose={() => setEditing(false)}
        />
      )}
    </>
  );
};
