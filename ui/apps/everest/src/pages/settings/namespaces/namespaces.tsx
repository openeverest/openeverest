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

import { useMemo } from 'react';
import { Table } from '@openeverest/ui-lib';
import { Typography } from '@mui/material';
import { MRT_ColumnDef } from 'material-react-table';
import { useNamespaces } from 'hooks/api/namespaces/useNamespaces';
import { Messages } from './namespaces.messages';
import EmptyStateNamespaces from 'components/empty-state-namespaces';

type NamespaceRow = { name: string };

export const Namespaces = () => {
  const { data: namespaces = [], isLoading } = useNamespaces({
    refetchInterval: 5 * 1000,
  });

  const namespacesData: NamespaceRow[] = useMemo(
    () => namespaces.map((ns) => ({ name: ns })),
    [namespaces]
  );

  const columns = useMemo<MRT_ColumnDef<NamespaceRow>[]>(
    () => [
      {
        accessorKey: 'name',
        header: 'Namespace',
        Cell: ({ cell }) => <Typography>{cell.getValue<string>()}</Typography>,
      },
    ],
    []
  );

  return (
    <>
      <Table
        getRowId={(row) => row.name}
        tableName="namespaces"
        noDataMessage={Messages.noDataMessage}
        emptyState={<EmptyStateNamespaces />}
        hideExpandAllIcon
        state={{
          isLoading: isLoading,
        }}
        columns={columns}
        data={namespacesData}
      />
    </>
  );
};
