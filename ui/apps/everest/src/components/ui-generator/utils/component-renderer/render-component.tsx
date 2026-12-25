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

import type { ReactNode } from 'react';
import React from 'react';
import {
  FieldType,
  type Component,
  type ComponentGroup,
  classifyComponent,
  isRowsComponent,
} from 'components/ui-generator/ui-generator.types';
import UIComponent from 'components/ui-generator/ui-component/ui-component';
import UIGroup from 'components/ui-generator/ui-group/ui-group';
import { generateFieldId } from './generate-field-id';
import { orderComponents } from './order-components';
import {
  DataSourceField,
  hasDataSource,
} from 'components/ui-generator/api-providers';
import { ComponentErrorBoundary } from 'components/ui-generator/component-error-boundary';
import { SecretField } from 'components/ui-generator/secret-field';
import { RowsField } from 'components/ui-generator/rows-field';
import { joinPath } from '../object-path';

export type RenderComponentProps = {
  item: Component | ComponentGroup;
  name: string;
  root?: string;
};

// Recursively renders UI components and groups.
export const renderComponent = ({
  item,
  name,
  root,
}: RenderComponentProps): ReactNode => {
  const fieldId = generateFieldId(item, name);
  const fieldName = joinPath(root, fieldId);
  const classified = classifyComponent(item);

  // A hidden container (authored or from group.modes) drops the whole subtree;
  // instance values stay in form defaults and pass through on submit.
  if (classified.kind === 'hidden-group') {
    return null;
  }

  if (classified.kind === 'group') {
    const group = classified.item;
    const children = orderComponents(
      group.components,
      group.componentsOrder
    ).map(([childKey, childItem]) => {
      const childName = `${fieldId}.${childKey}`;
      return (
        <React.Fragment key={childName}>
          {renderComponent({
            item: childItem,
            name: childName,
            root,
          })}
        </React.Fragment>
      );
    });

    return (
      <ComponentErrorBoundary key={fieldName} componentName={name}>
        <UIGroup key={fieldName} item={group} groupType={group.groupType}>
          {children}
        </UIGroup>
      </ComponentErrorBoundary>
    );
  }

  const leaf = classified.item;
  const children =
    leaf.uiType === FieldType.Secret ? (
      <ComponentErrorBoundary key={fieldName} componentName={name}>
        <SecretField item={leaf} name={fieldName} />
      </ComponentErrorBoundary>
    ) : leaf.uiType === FieldType.Map || leaf.uiType === FieldType.List ? (
      // A map or a list in a shape this version doesn't implement renders
      // nothing, like an unknown uiType (preprocess drops it; this covers forms
      // that skip preprocess).
      isRowsComponent(leaf) && (
        <ComponentErrorBoundary key={fieldName} componentName={name}>
          <RowsField item={leaf} name={fieldName}>
            {(row, rowRoot) =>
              renderComponent({ item: row, name: `${name}.row`, root: rowRoot })
            }
          </RowsField>
        </ComponentErrorBoundary>
      )
    ) : hasDataSource(leaf) ? (
      <ComponentErrorBoundary key={fieldName} componentName={name}>
        <DataSourceField item={leaf} name={fieldName}>
          {(patchedItem: Component) => (
            <UIComponent key={fieldName} item={patchedItem} name={fieldName} />
          )}
        </DataSourceField>
      </ComponentErrorBoundary>
    ) : (
      <UIComponent key={fieldName} item={leaf} name={fieldName} />
    );

  return (
    <ComponentErrorBoundary key={fieldName} componentName={name}>
      {children}
    </ComponentErrorBoundary>
  );
};
