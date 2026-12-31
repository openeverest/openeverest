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

import { fireEvent, render, screen } from '@testing-library/react';
import KeyValueSummary from './key-value-summary';

const entries = [
  { key: 'service.beta.kubernetes.io/aws-load-balancer-type', value: 'nlb' },
  { key: 'team', value: 'db' },
];

it('keeps the entries behind a count until it opens the dialog', () => {
  render(
    <KeyValueSummary entries={entries} label="Annotations" dataTestId="anno" />
  );

  const toggle = screen.getByTestId('anno-toggle');
  expect(toggle).toHaveTextContent('2 entries');
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
  expect(screen.queryByText('nlb')).toBeNull();

  fireEvent.click(toggle);
  expect(screen.getByRole('dialog')).toHaveAccessibleName('Annotations');
  expect(
    screen.getByText('service.beta.kubernetes.io/aws-load-balancer-type')
  ).toBeInTheDocument();
  expect(screen.getByText('nlb')).toBeInTheDocument();
  expect(screen.getByText('db')).toBeInTheDocument();

  fireEvent.click(screen.getByTestId('close-dialog-icon'));
  expect(toggle).toHaveAttribute('aria-expanded', 'false');
});

it('counts a single entry in the singular', () => {
  render(<KeyValueSummary entries={[entries[1]]} label="Annotations" />);

  expect(screen.getByTestId('key-value-summary-toggle')).toHaveTextContent(
    '1 entry'
  );
});

it('copies every entry as the lines of a YAML map', () => {
  const writeText = vi.fn();
  Object.assign(navigator, { clipboard: { writeText } });

  render(<KeyValueSummary entries={entries} label="Annotations" />);
  fireEvent.click(screen.getByTestId('key-value-summary-toggle'));
  fireEvent.click(screen.getByRole('button', { name: 'Copy all' }));

  expect(writeText).toHaveBeenCalledWith(
    'service.beta.kubernetes.io/aws-load-balancer-type: "nlb"\nteam: "db"'
  );
});

it('offers no copy when a row shows a mask', () => {
  Object.assign(navigator, { clipboard: { writeText: vi.fn() } });

  render(
    <KeyValueSummary
      entries={[
        { key: 'TOKEN', value: '***************', masked: true },
        { key: 'REGION', value: 'eu-west-1' },
      ]}
      label="Environment"
    />
  );
  fireEvent.click(screen.getByTestId('key-value-summary-toggle'));

  expect(screen.getByText('eu-west-1')).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: 'Copy all' })).toBeNull();
});

describe('with entries that have no key, as a list has', () => {
  const values = [{ value: '10.0.0.0/8' }, { value: '192.168.0.0/16' }];

  it('shows the values alone, with no key column', () => {
    render(<KeyValueSummary entries={values} label="Source ranges" />);

    const toggle = screen.getByTestId('key-value-summary-toggle');
    expect(toggle).toHaveTextContent('2 entries');

    fireEvent.click(toggle);
    expect(
      screen.getAllByRole('columnheader').map((header) => header.textContent)
    ).toEqual(['Value']);
    expect(screen.getAllByRole('row')[1].querySelectorAll('td')).toHaveLength(
      1
    );
    expect(screen.getByText('192.168.0.0/16')).toBeInTheDocument();
  });

  it('copies the values as the items of a YAML list', () => {
    const writeText = vi.fn();
    Object.assign(navigator, { clipboard: { writeText } });

    render(<KeyValueSummary entries={values} label="Source ranges" />);
    fireEvent.click(screen.getByTestId('key-value-summary-toggle'));
    fireEvent.click(screen.getByRole('button', { name: 'Copy all' }));

    expect(writeText).toHaveBeenCalledWith(
      '- "10.0.0.0/8"\n- "192.168.0.0/16"'
    );
  });

  it('offers no copy when a value shows a mask', () => {
    Object.assign(navigator, { clipboard: { writeText: vi.fn() } });

    render(
      <KeyValueSummary
        entries={[{ value: '***************', masked: true }]}
        label="Tokens"
      />
    );
    fireEvent.click(screen.getByTestId('key-value-summary-toggle'));

    expect(screen.getByText('***************')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Copy all' })).toBeNull();
  });
});
