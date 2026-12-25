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

import { render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { LegacyDatabasesRedirect } from './legacy-databases-redirect';

const CurrentLocation = () => {
  const { pathname, search, hash } = useLocation();
  return <span data-testid="location">{`${pathname}${search}${hash}`}</span>;
};

const renderAt = (url: string) =>
  render(
    <MemoryRouter initialEntries={[url]}>
      <Routes>
        <Route path="databases/*" element={<LegacyDatabasesRedirect />} />
        <Route path="instances/*" element={<CurrentLocation />} />
      </Routes>
    </MemoryRouter>
  );

describe('LegacyDatabasesRedirect', () => {
  it('redirects the old list URL to the instances list', () => {
    renderAt('/databases');
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/instances$/);
  });

  it('keeps the rest of an old instance URL, its query and hash', () => {
    renderAt('/databases/ns-1/mongo-prod/backups?page=2#top');
    expect(screen.getByTestId('location')).toHaveTextContent(
      '/instances/ns-1/mongo-prod/backups?page=2#top'
    );
  });
});
