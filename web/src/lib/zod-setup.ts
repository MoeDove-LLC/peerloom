import { z } from 'zod'

// zod probes for eval at start-up, which our content security policy blocks
// and reports. Import this before any module that builds a schema.
z.config({ jitless: true })
