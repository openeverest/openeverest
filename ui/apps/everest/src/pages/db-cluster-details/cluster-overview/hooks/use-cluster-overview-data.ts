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

import { useContext, useMemo } from 'react';
import { useParams } from 'react-router-dom';
import { DbInstanceContext } from '../../dbCluster.context';
import { useDbInstanceCredentials } from 'hooks/api/db-instances/useCreateDbInstance';
import { useProviders } from 'hooks/api/providers';
import { useBackupClassesList } from 'hooks/api/backup-classes/useBackupClasses';
import { useClusterName } from 'hooks/api/useClusterName';
import { preprocessSchema } from 'components/ui-generator/utils/preprocess/preprocess-schema';
import type {
  Section,
  TopologyUISchemas,
} from 'components/ui-generator/ui-generator.types';
import type { Provider } from 'shared-types/api.types';
import { collectSectionFields } from '../utils/cluster-overview.helpers';
import type { SectionField } from '../utils/cluster-overview.helpers';
import { getPossibleTopologies } from '../utils/possible-topologies';
import { widgetSummaryRegistry } from 'pages/database-form/widget-registry';
import {
  flattenObject,
  formatDisplayValue,
  formatPath,
  parsePath,
} from 'components/ui-generator/utils/object-path';
import { collectAllSchemaPaths } from 'components/ui-generator/utils/schema-walker';
import { getInstanceTopology } from 'utils/default-topology';
import { hasConnectionDetails } from 'utils/instance-gating';
import { getProvisionedSizes } from 'utils/provisioned-storage';

export interface SchemaSectionCard {
  key: string;
  title: string;
  fields: SectionField[];
}

export interface UncoveredField {
  label: string;
  value: string;
}

export const useClusterOverviewData = () => {
  const { instanceName, namespace = '' } = useParams();
  const { instance, isLoading, canReadCredentials } =
    useContext(DbInstanceContext);

  const { data: credentials } = useDbInstanceCredentials(
    instanceName || '',
    namespace,
    {
      // Published once and valid through later changes, so an upgrade
      // doesn't hide them.
      enabled:
        canReadCredentials && !!instanceName && hasConnectionDetails(instance),
    }
  );

  const { data: providers } = useProviders();

  // Backups & PITR are only available once the provider exposes backup classes,
  // mirroring the wizard's backup step gate.
  const clusterName = useClusterName();
  const { data: backupClasses = [] } = useBackupClassesList(clusterName);
  const backupsSupported = backupClasses.length > 0;

  const provider: Provider | undefined = useMemo(
    () =>
      instance?.spec?.providerRef?.name && providers
        ? providers.find(
            (p) => p.metadata?.name === instance.spec.providerRef.name
          )
        : undefined,
    [instance?.spec?.providerRef?.name, providers]
  );

  const topologyType = getInstanceTopology(instance, provider);

  const { sections, sectionsOrder } = useMemo(() => {
    const empty = {
      sections: {} as Record<string, Section>,
      sectionsOrder: [] as string[],
    };
    if (!provider?.spec?.uiSchema) return empty;

    const schema = preprocessSchema(
      provider.spec.uiSchema as TopologyUISchemas,
      provider
    );
    // An unknown topology is the only one, or a stand-in to show values with:
    // possibleTopologies keeps the latter from being edited. A known one that
    // has no form gets no stand-in, which would edit it as another topology.
    const topology = topologyType
      ? schema[topologyType]
      : Object.values(schema)[0];

    if (!topology) return empty;

    return {
      sections: topology.sections,
      sectionsOrder: topology.sectionsOrder ?? Object.keys(topology.sections),
    };
  }, [provider, topologyType]);

  const topologyWithoutForm =
    provider && topologyType && !provider.spec?.uiSchema?.[topologyType]
      ? topologyType
      : undefined;

  // Schema-driven section cards
  const instanceAsRecord = instance as unknown as Record<string, unknown>;

  const schemaSectionCards: SchemaSectionCard[] = useMemo(() => {
    if (!instance || !sections) return [];
    const provisionedSizes = getProvisionedSizes(instance);

    return sectionsOrder
      .map((sectionKey) => {
        const section = sections[sectionKey];
        if (!section) return null;

        return {
          key: sectionKey,
          title: section.label ?? sectionKey,
          fields: collectSectionFields(
            section.components,
            instanceAsRecord,
            section.componentsOrder,
            widgetSummaryRegistry,
            provisionedSizes
          ),
        };
      })
      .filter(Boolean) as SchemaSectionCard[];
  }, [instance, sections, sectionsOrder, instanceAsRecord]);

  // TODO add more tests
  // Uncovered fields (not in schema)
  const otherFields: UncoveredField[] = useMemo(() => {
    if (!instance) return [];

    // Canonicalize so authored bracket/quote variants match flattenObject keys.
    const coveredPaths = new Set(
      [...collectAllSchemaPaths(sections)].map((path) =>
        formatPath(parsePath(path))
      )
    );
    coveredPaths.add('metadata.name');
    coveredPaths.add('spec.provider');
    coveredPaths.add('spec.topology.type');

    return flattenObject(instance.spec, 'spec')
      .filter(({ key }) => !coveredPaths.has(key))
      .map(({ key, value }) => ({
        label: key,
        value: formatDisplayValue(value),
      }));
  }, [instance, sections]);

  return {
    instanceName,
    namespace,
    instance,
    isLoading,
    credentials,
    schemaSectionCards,
    otherFields,
    provider,
    sections,
    possibleTopologies: getPossibleTopologies(instance, provider),
    topologyWithoutForm,
    backupsSupported,
    selectedTopology: instance?.spec?.topology?.type,
  };
};
