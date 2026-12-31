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

import { Button } from '@mui/material';
import { TextInput } from '@openeverest/ui-lib';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { z } from 'zod';
import { AxiosError, AxiosHeaders } from 'axios';
import { FormDialog } from './form-dialog';
import { AuthorizationFormError } from './authorization-form-error';

enum DataFields {
  name = 'name',
}

const defaultValues = {
  [DataFields.name]: 'Test',
};

const schema = z.object({
  [DataFields.name]: z.string().nonempty(),
});
const nameFieldPaths = [DataFields.name];
const noFieldPaths: [] = [];

type DataType = z.infer<typeof schema>;

const Wrapper = () => {
  const [open, setOpen] = useState(false);

  const handleClose = () => {
    setOpen(false);
  };

  const onSubmit = (data: DataType) => {
    alert(data);
  };

  return (
    <div>
      <Button onClick={() => setOpen(true)}>Open Modal</Button>
      <FormDialog
        isOpen={open}
        closeModal={handleClose}
        headerMessage="Add name"
        onSubmit={onSubmit}
        submitMessage="Add"
        schema={schema}
        defaultValues={defaultValues}
      >
        <TextInput name={DataFields.name} label="Name" isRequired />
      </FormDialog>
    </div>
  );
};

describe('FormDialog', () => {
  it('should render correctly', () => {
    render(<Wrapper />);
    const openModalButton = screen.getByText('Open Modal');
    fireEvent.click(openModalButton);
    expect(screen.getByText('Add name')).toBeInTheDocument();
  });

  it('should render with correct fields', () => {
    render(<Wrapper />);
    const openModalButton = screen.getByText('Open Modal');
    fireEvent.click(openModalButton);
    expect(screen.getByText('Name')).toBeInTheDocument();
  });

  it('should close dialog when form is not dirty and there is a click outside', () => {
    const closeModal = vi.fn();

    render(
      <FormDialog
        isOpen
        closeModal={closeModal}
        headerMessage="Test click"
        onSubmit={vi.fn()}
        schema={schema}
        defaultValues={defaultValues}
        submitMessage="Add"
      >
        <TextInput name={DataFields.name} label="Name" isRequired />
      </FormDialog>
    );

    const backdrop = document.body
      .getElementsByClassName('MuiModal-backdrop')
      .item(0);

    expect(backdrop).not.toBeNull();
    fireEvent.click(backdrop!);

    expect(closeModal).toHaveBeenCalled();
  });

  it('should keep dialog open when form is dirty and there is a click outside', async () => {
    const closeModal = vi.fn();

    render(
      <FormDialog
        isOpen
        closeModal={closeModal}
        headerMessage="Test click"
        onSubmit={vi.fn()}
        schema={schema}
        defaultValues={defaultValues}
        submitMessage="Add"
      >
        <TextInput name={DataFields.name} label="Name" isRequired />
      </FormDialog>
    );

    fireEvent.change(screen.getByTestId('text-input-name'), {
      target: { value: 'John' },
    });

    await waitFor(() => screen.getByDisplayValue('John'));

    const backdrop = document.body
      .getElementsByClassName('MuiModal-backdrop')
      .item(0);

    expect(backdrop).not.toBeNull();
    fireEvent.click(backdrop!);

    expect(closeModal).not.toHaveBeenCalled();
  });

  it('submits only its own form when opened inside another form', async () => {
    const parentSubmit = vi.fn((e: React.FormEvent) => e.preventDefault());
    const onSubmit = vi.fn();

    render(
      <form onSubmit={parentSubmit}>
        <FormDialog
          isOpen
          closeModal={vi.fn()}
          headerMessage="Nested"
          onSubmit={onSubmit}
          schema={schema}
          defaultValues={defaultValues}
          submitMessage="Add"
        >
          <TextInput name={DataFields.name} label="Name" isRequired />
        </FormDialog>
      </form>
    );

    fireEvent.submit(screen.getByRole('textbox', { name: 'Name' }));

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
    expect(parentSubmit).not.toHaveBeenCalled();
  });

  it('routes structured 403 causes to form fields', async () => {
    const error = new AxiosError('Forbidden', '403', undefined, undefined, {
      data: {
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'name',
            message: 'You cannot save this name.',
          },
        ],
      },
      status: 403,
      statusText: 'Forbidden',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });

    const renderDialog = (error?: unknown) => (
      <FormDialog
        isOpen
        closeModal={vi.fn()}
        headerMessage="Edit"
        onSubmit={vi.fn()}
        schema={schema}
        defaultValues={defaultValues}
      >
        {(methods) => (
          <>
            <AuthorizationFormError
              methods={methods}
              error={error}
              fieldPaths={nameFieldPaths}
            />
            <TextInput name={DataFields.name} label="Name" isRequired />
          </>
        )}
      </FormDialog>
    );
    const { rerender } = render(renderDialog());

    rerender(renderDialog(error));

    expect(await screen.findByText('You cannot save this name.')).toBeVisible();
    await waitFor(() =>
      expect(screen.getByRole('textbox', { name: 'Name' })).toHaveFocus()
    );
  });

  it('settles when field props are new inline values', async () => {
    const error = new AxiosError('Forbidden', '403', undefined, undefined, {
      data: {
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'name',
            message: 'You cannot save this name.',
          },
        ],
      },
      status: 403,
      statusText: 'Forbidden',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });
    const renderDialog = (submissionError?: unknown) => (
      <FormDialog
        isOpen
        closeModal={vi.fn()}
        headerMessage="Edit"
        onSubmit={vi.fn()}
        schema={schema}
        defaultValues={defaultValues}
      >
        {(methods) => (
          <>
            <AuthorizationFormError
              methods={methods}
              error={submissionError}
              fieldPaths={[DataFields.name]}
              fieldAliases={{}}
            />
            <TextInput name={DataFields.name} label="Name" isRequired />
          </>
        )}
      </FormDialog>
    );
    const { rerender } = render(renderDialog());

    rerender(renderDialog(error));
    expect(await screen.findByText('You cannot save this name.')).toBeVisible();
  });

  it('clears owned server errors when a retry starts', async () => {
    const error = new AxiosError('Forbidden', '403', undefined, undefined, {
      data: {
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'name',
            message: 'You cannot save this name.',
          },
        ],
      },
      status: 403,
      statusText: 'Forbidden',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });
    const renderDialog = (submissionError?: unknown) => (
      <FormDialog
        isOpen
        closeModal={vi.fn()}
        headerMessage="Edit"
        onSubmit={vi.fn()}
        schema={schema}
        defaultValues={defaultValues}
      >
        {(methods) => (
          <>
            <AuthorizationFormError
              methods={methods}
              error={submissionError}
              fieldPaths={nameFieldPaths}
            />
            <TextInput name={DataFields.name} label="Name" isRequired />
          </>
        )}
      </FormDialog>
    );
    const { rerender } = render(renderDialog(error));
    expect(await screen.findByText('You cannot save this name.')).toBeVisible();

    rerender(renderDialog());

    await waitFor(() =>
      expect(
        screen.queryByText('You cannot save this name.')
      ).not.toBeInTheDocument()
    );
  });

  it('allows retrying a valid form with only an authorization error', async () => {
    const error = new AxiosError('Forbidden', '403', undefined, undefined, {
      data: {
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            field: 'name',
            message: 'You cannot save this name.',
          },
        ],
      },
      status: 403,
      statusText: 'Forbidden',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });
    const onSubmit = vi.fn();
    const RetryDialog = () => {
      const [submissionError, setSubmissionError] = useState<unknown>(error);
      return (
        <FormDialog
          isOpen
          closeModal={vi.fn()}
          headerMessage="Edit"
          onSubmit={() => {
            onSubmit();
            setSubmissionError(undefined);
          }}
          schema={schema}
          defaultValues={defaultValues}
        >
          {(methods) => (
            <>
              <AuthorizationFormError
                methods={methods}
                error={submissionError}
                fieldPaths={nameFieldPaths}
              />
              <TextInput name={DataFields.name} label="Name" isRequired />
            </>
          )}
        </FormDialog>
      );
    };

    render(<RetryDialog />);

    expect(await screen.findByText('You cannot save this name.')).toBeVisible();
    const submit = screen.getByTestId('form-dialog-create');
    expect(submit).toBeEnabled();
    fireEvent.click(submit);

    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    await waitFor(() =>
      expect(
        screen.queryByText('You cannot save this name.')
      ).not.toBeInTheDocument()
    );
  });

  it('shows an unmapped 403 at dialog level', async () => {
    const error = new AxiosError('Forbidden', '403', undefined, undefined, {
      data: {
        reason: 'Forbidden',
        causes: [
          {
            reason: 'MissingPermission',
            required: [
              {
                resource: 'instances',
                action: 'update',
                cluster: 'main',
                namespace: 'dev',
                name: 'orders',
              },
            ],
          },
        ],
      },
      status: 403,
      statusText: 'Forbidden',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    });

    render(
      <FormDialog
        isOpen
        closeModal={vi.fn()}
        headerMessage="Edit"
        onSubmit={vi.fn()}
        schema={schema}
        defaultValues={defaultValues}
      >
        {(methods) => (
          <>
            <AuthorizationFormError
              methods={methods}
              error={error}
              fieldPaths={noFieldPaths}
            />
            <TextInput name={DataFields.name} label="Name" isRequired />
          </>
        )}
      </FormDialog>
    );

    expect(
      await screen.findByText(
        'The changes could not be saved with your current access.'
      )
    ).toBeVisible();
    expect(
      screen.getByText(
        'You need update on instances main/dev/orders to submit this value.'
      )
    ).toBeVisible();
  });
});
