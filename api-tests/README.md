# OpenEverest API integration tests

Before running tests you need to [run Everest locally](../CONTRIBUTING.md#run-everest-locally).

Tests never hard-code the core namespace or Service names: they read the namespace from `OPENEVEREST_NAMESPACE`, which `make` sets to the one `make deploy` installs into unless you set it, and reach the server through `OPENEVEREST_URL` (`http://localhost:8080` by default). CI installs core into a namespace of its own per run, under a Service name that isn't the default, and also runs the suite on an install migrated from v1, in the nightly v1-to-v2 Tier 1 lane ([test/v1tov2/README.md](../test/v1tov2/README.md#lanes)).

## Running integration tests
There are several ways running tests
```
  npx playwright test
    Runs the end-to-end tests.

  npx playwright test tests/test.spec.ts
    Runs the specific tests.

  npx playwright test --ui
    Starts the interactive UI mode.

  npx playwright test --debug
    Runs the tests in debug mode.

  npx playwright codegen
    Auto generate tests with Codegen.
```

or
```bash
   make test
```

## CLI commands

There is a `cli` entity which is accessible during test and allows executing CLI commands on the host

Example usage:
```javascript

import { test, expect } from '@fixtures';

test('check mongodb-operator is installed', async ({ cli }) => {
    const output = await cli.execSilent('kubectl get pods --namespace=everest');
    await output.assertSuccess();
    await output.outContains('mongodb-operator');
});
```
