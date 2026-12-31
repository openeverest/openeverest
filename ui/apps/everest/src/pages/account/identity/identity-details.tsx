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

import {
  Accordion,
  AccordionDetails,
  AccordionSummary,
  Box,
  Typography,
} from '@mui/material';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import type { HttpApi } from '@generated/api-types';
import { LabeledContent } from '@openeverest/ui-lib';
import { Messages } from './identity-page.messages';

interface IdentityDetailsProps {
  identity: HttpApi.components['schemas']['WhoAmI'];
}

export const IdentityDetails = ({ identity }: IdentityDetailsProps) => (
  <Accordion
    defaultExpanded={false}
    elevation={0}
    sx={(theme) => ({
      border: `1px solid ${theme.palette.dividers?.divider}`,
      borderRadius: theme.spacing(1),
      boxShadow: 'none',
      backgroundColor: 'transparent',
      '&:before': { display: 'none' },
    })}
  >
    <AccordionSummary expandIcon={<ExpandMoreIcon />}>
      <Typography variant="sectionHeading">
        {Messages.technicalDetails}
      </Typography>
    </AccordionSummary>
    <AccordionDetails>
      <LabeledContent label={Messages.subject}>
        {identity.subject}
      </LabeledContent>
      {identity.kind === 'sso' && (
        <LabeledContent label={Messages.issuer}>
          {identity.issuer}
        </LabeledContent>
      )}
      <LabeledContent label={Messages.roles} caption={Messages.roleSource}>
        {identity.effectiveRules === null ? (
          Messages.rolesUnavailable
        ) : identity.roles.length ? (
          <Box component="ul" sx={{ my: 0, pl: 3 }}>
            {identity.roles.map(({ name, via, group }) => (
              <li key={JSON.stringify([name, via, group])}>
                {via === 'user'
                  ? Messages.viaUser(name)
                  : Messages.viaGroup(name, group)}
              </li>
            ))}
          </Box>
        ) : (
          Messages.noRoles
        )}
      </LabeledContent>
    </AccordionDetails>
  </Accordion>
);
