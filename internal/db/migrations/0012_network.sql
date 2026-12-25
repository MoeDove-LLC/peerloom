-- Devices may answer SNMP on another port, and a failed poll keeps its time.
ALTER TABLE switches ADD COLUMN snmp_port INTEGER NOT NULL DEFAULT 161 CHECK (snmp_port BETWEEN 1 AND 65535);
ALTER TABLE switches ADD COLUMN last_attempt_at TEXT;
-- Set when a device renumbered its interfaces. Holds the proposed remap until
-- an operator decides, because following it moves members to other ports.
ALTER TABLE switches ADD COLUMN index_shift TEXT CHECK (index_shift IS NULL OR json_valid(index_shift));
-- 1 when the last poll did not find the port on the device.
ALTER TABLE switch_ports ADD COLUMN missing INTEGER NOT NULL DEFAULT 0 CHECK (missing IN (0,1));
