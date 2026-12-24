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
  Stack,
  Typography,
} from '@mui/material';
import { GroupDescription } from '../group-description';
import { AccordionWrapperProps } from './accordion-wrapper.types';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';

// TODO can be customizable with props
const AccordionWrapper = ({
  children,
  label,
  description,
}: AccordionWrapperProps) => {
  return (
    <Accordion defaultExpanded>
      {(label || description) && (
        <AccordionSummary expandIcon={<ExpandMoreIcon />}>
          <Stack sx={{ gap: 0.5 }}>
            {/* {hasError && (
                            <ErrorOutlineIcon
                                color="error"
                                sx={{ mr: 1, position: 'relative', bottom: 1 }}
                            />
                        )} */}
            {label && (
              <Typography
                variant="sectionHeading"
                sx={{
                  textTransform: 'capitalize',
                }}
              >
                {label}
              </Typography>
            )}
            {description && <GroupDescription description={description} />}
          </Stack>
        </AccordionSummary>
      )}
      <AccordionDetails style={{ display: 'flex', flexDirection: 'column' }}>
        {children}
      </AccordionDetails>
    </Accordion>
  );
};
export default AccordionWrapper;
