import { execFileSync } from 'child_process';
import dotenv from 'dotenv';
import path from 'path';
import { fileURLToPath } from 'url';

const __filename = fileURLToPath(import.meta.url); // get the resolved path to the file
const __dirname = path.dirname(__filename); // get the name of the directory
const envFilePath = path.resolve(__dirname, './.e2e', '.env');

dotenv.config({ path: envFilePath });

const createE2EUser = () => {
  const { RBAC_USER, RBAC_PASSWORD } = process.env;

  if (!RBAC_USER || !RBAC_PASSWORD) {
    throw new Error('RBAC_USER and RBAC_PASSWORD are required');
  }

  const everestctl = path.resolve(__dirname, '../../../bin/everestctl');
  const accounts = execFileSync(
    everestctl,
    ['accounts', 'list', '--no-headers', '--columns', 'user'],
    { encoding: 'utf8' }
  )
    .split(/\s+/)
    .filter(Boolean);

  if (!accounts.includes(RBAC_USER)) {
    execFileSync(
      everestctl,
      ['accounts', 'create', '-u', RBAC_USER, '-p', RBAC_PASSWORD],
      { stdio: 'inherit' }
    );
  }
};

createE2EUser();
