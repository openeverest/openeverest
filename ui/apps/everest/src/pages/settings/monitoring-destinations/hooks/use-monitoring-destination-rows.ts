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

import { useMonitoringBindingsForNamespaces } from 'hooks/api/monitoring-bindings';
import { useMonitoringClasses } from 'hooks/api/monitoring-classes';
import { useMonitoringDestinationsForNamespaces } from 'hooks/api/monitoring-destinations';
import { useNamespaceOperationReviews } from 'hooks/api/self-access-reviews/useNamespaceOperationReviews';
import { MonitoringClass } from 'shared-types/monitoring-destinations.types';
import { toMonitoringDestinationRows } from '../monitoring-destinations.utils';

const NO_CLASSES: MonitoringClass[] = [];

// The destinations of every namespace the user can read, with the instances
// using each where the user can read the bindings.
export const useMonitoringDestinationRows = () => {
  const destinationPermissions = useNamespaceOperationReviews(
    (cluster, namespace) => ({
      operation: 'listMonitoringDestinations',
      params: { cluster, namespace },
    })
  );
  const bindingPermissions = useNamespaceOperationReviews(
    (cluster, namespace) => ({
      operation: 'listMonitoringBindings',
      params: { cluster, namespace },
    })
  );
  const { data: classes = NO_CLASSES, isError: classesError } =
    useMonitoringClasses();

  const readNamespaces = destinationPermissions.queryableNamespaces;
  const bindingNamespaces = bindingPermissions.queryableNamespaces;
  const destinationResults =
    useMonitoringDestinationsForNamespaces(readNamespaces);
  const bindingResults = useMonitoringBindingsForNamespaces(bindingNamespaces);

  const rows = toMonitoringDestinationRows(
    readNamespaces.map((namespace, index) => ({
      namespace,
      destinations: destinationResults[index]?.data ?? [],
      bindings:
        bindingResults[bindingNamespaces.indexOf(namespace)]?.data ?? [],
    })),
    classes
  );

  return {
    rows,
    classes,
    isDenied: destinationPermissions.isDenied,
    isLoading:
      destinationPermissions.isLoading ||
      bindingPermissions.isLoading ||
      destinationResults.some((result) => result.isLoading),
    isError:
      destinationPermissions.isError ||
      bindingPermissions.isError ||
      classesError ||
      destinationResults.some((result) => result.isError) ||
      bindingResults.some((result) => result.isError),
  };
};
