-- Every record that people edit as a whole counts its changes. A save names the
-- version its form was opened with, and is refused when the record has moved on.
-- Triggers do the counting, so no writer can forget: not a handler, not a
-- background job, not a command. A write that changes nothing counts nothing,
-- and what polling or a login leaves behind is not listed here on purpose.
-- A new column that a form shows belongs in the trigger of its table; the test
-- TestVersionTriggers fails until somebody has decided.

-- MAC self-service had two answers and now has three. "true" meant managers.
UPDATE settings SET value = json_set(value, '$.memberMacs', CASE json_type(value, '$.memberMacs') WHEN 'true' THEN 'managers' ELSE 'off' END)
WHERE key = 'ports' AND json_type(value, '$.memberMacs') IN ('true', 'false');

ALTER TABLE facilities ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE infrastructures ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE racks ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE vendors ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE switches ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE switch_ports ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE console_servers ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE console_connections ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE equipment ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE vlans ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE ports ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE core_bundles ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE patch_panels ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE routers ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE irr_sources ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE contacts ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE contact_groups ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE tags ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE member_notes ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE documents ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE document_folders ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE settings ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE users ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
-- The version of the record that an entry led to, to name the right person in a
-- conflict. Empty in older entries.
ALTER TABLE audit_log ADD COLUMN version INTEGER;

CREATE TRIGGER facilities_version AFTER UPDATE OF name, short_name, tag, address, city, country, noc_phone, noc_email, office_phone, office_email, peeringdb_id, notes ON facilities
WHEN (OLD.name, OLD.short_name, OLD.tag, OLD.address, OLD.city, OLD.country, OLD.noc_phone, OLD.noc_email, OLD.office_phone, OLD.office_email, OLD.peeringdb_id, OLD.notes)
  IS NOT (NEW.name, NEW.short_name, NEW.tag, NEW.address, NEW.city, NEW.country, NEW.noc_phone, NEW.noc_email, NEW.office_phone, NEW.office_email, NEW.peeringdb_id, NEW.notes)
BEGIN UPDATE facilities SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER infrastructures_version AFTER UPDATE OF name, short_name, is_primary, country, peeringdb_id, ixf_id, hide_from_ixf, notes ON infrastructures
WHEN (OLD.name, OLD.short_name, OLD.is_primary, OLD.country, OLD.peeringdb_id, OLD.ixf_id, OLD.hide_from_ixf, OLD.notes)
  IS NOT (NEW.name, NEW.short_name, NEW.is_primary, NEW.country, NEW.peeringdb_id, NEW.ixf_id, NEW.hide_from_ixf, NEW.notes)
BEGIN UPDATE infrastructures SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER racks_version AFTER UPDATE OF facility_id, name, colo_reference, height, kind, u_from, notes ON racks
WHEN (OLD.facility_id, OLD.name, OLD.colo_reference, OLD.height, OLD.kind, OLD.u_from, OLD.notes)
  IS NOT (NEW.facility_id, NEW.name, NEW.colo_reference, NEW.height, NEW.kind, NEW.u_from, NEW.notes)
BEGIN UPDATE racks SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER vendors_version AFTER UPDATE OF name, short_name, lag_prefix ON vendors
WHEN (OLD.name, OLD.short_name, OLD.lag_prefix)
  IS NOT (NEW.name, NEW.short_name, NEW.lag_prefix)
BEGIN UPDATE vendors SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER switches_version AFTER UPDATE OF infrastructure_id, rack_id, vendor_id, name, hostname, snmp_port, snmp_community_enc, mgmt_ipv4, mgmt_ipv6, mgmt_mac, model, active, poll, asn, loopback_ip, loopback_name, notes ON switches
WHEN (OLD.infrastructure_id, OLD.rack_id, OLD.vendor_id, OLD.name, OLD.hostname, OLD.snmp_port, OLD.snmp_community_enc, OLD.mgmt_ipv4, OLD.mgmt_ipv6, OLD.mgmt_mac, OLD.model, OLD.active, OLD.poll, OLD.asn, OLD.loopback_ip, OLD.loopback_name, OLD.notes)
  IS NOT (NEW.infrastructure_id, NEW.rack_id, NEW.vendor_id, NEW.name, NEW.hostname, NEW.snmp_port, NEW.snmp_community_enc, NEW.mgmt_ipv4, NEW.mgmt_ipv6, NEW.mgmt_mac, NEW.model, NEW.active, NEW.poll, NEW.asn, NEW.loopback_ip, NEW.loopback_name, NEW.notes)
BEGIN UPDATE switches SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER switch_ports_version AFTER UPDATE OF switch_id, role, name, if_name, active ON switch_ports
WHEN (OLD.switch_id, OLD.role, OLD.name, OLD.if_name, OLD.active)
  IS NOT (NEW.switch_id, NEW.role, NEW.name, NEW.if_name, NEW.active)
BEGIN UPDATE switch_ports SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER console_servers_version AFTER UPDATE OF name, hostname, vendor_id, rack_id, model, serial, active, notes ON console_servers
WHEN (OLD.name, OLD.hostname, OLD.vendor_id, OLD.rack_id, OLD.model, OLD.serial, OLD.active, OLD.notes)
  IS NOT (NEW.name, NEW.hostname, NEW.vendor_id, NEW.rack_id, NEW.model, NEW.serial, NEW.active, NEW.notes)
BEGIN UPDATE console_servers SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER console_connections_version AFTER UPDATE OF console_server_id, member_id, port, description, serial_settings, notes ON console_connections
WHEN (OLD.console_server_id, OLD.member_id, OLD.port, OLD.description, OLD.serial_settings, OLD.notes)
  IS NOT (NEW.console_server_id, NEW.member_id, NEW.port, NEW.description, NEW.serial_settings, NEW.notes)
BEGIN UPDATE console_connections SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER equipment_version AFTER UPDATE OF member_id, rack_id, name, description ON equipment
WHEN (OLD.member_id, OLD.rack_id, OLD.name, OLD.description)
  IS NOT (NEW.member_id, NEW.rack_id, NEW.name, NEW.description)
BEGIN UPDATE equipment SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER vlans_version AFTER UPDATE OF infrastructure_id, name, tag, config_name, private, in_matrix, in_peering_tool, export_ixf, notes ON vlans
WHEN (OLD.infrastructure_id, OLD.name, OLD.tag, OLD.config_name, OLD.private, OLD.in_matrix, OLD.in_peering_tool, OLD.export_ixf, OLD.notes)
  IS NOT (NEW.infrastructure_id, NEW.name, NEW.tag, NEW.config_name, NEW.private, NEW.in_matrix, NEW.in_peering_tool, NEW.export_ixf, NEW.notes)
BEGIN UPDATE vlans SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER ports_version AFTER UPDATE OF member_id, name, description, mtu, tagged, lag_number, lag, lacp_fast ON ports
WHEN (OLD.member_id, OLD.name, OLD.description, OLD.mtu, OLD.tagged, OLD.lag_number, OLD.lag, OLD.lacp_fast)
  IS NOT (NEW.member_id, NEW.name, NEW.description, NEW.mtu, NEW.tagged, NEW.lag_number, NEW.lag, NEW.lacp_fast)
BEGIN UPDATE ports SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER core_bundles_version AFTER UPDATE OF kind, description, graph_title, enabled, bfd, stp, cost, preference, subnet ON core_bundles
WHEN (OLD.kind, OLD.description, OLD.graph_title, OLD.enabled, OLD.bfd, OLD.stp, OLD.cost, OLD.preference, OLD.subnet)
  IS NOT (NEW.kind, NEW.description, NEW.graph_title, NEW.enabled, NEW.bfd, NEW.stp, NEW.cost, NEW.preference, NEW.subnet)
BEGIN UPDATE core_bundles SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER patch_panels_version AFTER UPDATE OF rack_id, name, colo_reference, cable, connector, colo_numbering, port_prefix, installed_on, active, default_chargeable, u_position, mounted, notes ON patch_panels
WHEN (OLD.rack_id, OLD.name, OLD.colo_reference, OLD.cable, OLD.connector, OLD.colo_numbering, OLD.port_prefix, OLD.installed_on, OLD.active, OLD.default_chargeable, OLD.u_position, OLD.mounted, OLD.notes)
  IS NOT (NEW.rack_id, NEW.name, NEW.colo_reference, NEW.cable, NEW.connector, NEW.colo_numbering, NEW.port_prefix, NEW.installed_on, NEW.active, NEW.default_chargeable, NEW.u_position, NEW.mounted, NEW.notes)
BEGIN UPDATE patch_panels SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER routers_version AFTER UPDATE OF handle, pair_id, vlan_id, family, kind, name, short_name, router_id, peering_ip, asn, software, software_version, os, os_version, mgmt_host, looking_glass_url, looking_glass_access, quarantine, large_communities, rpki, pass_well_known, skip_md5 ON routers
WHEN (OLD.handle, OLD.pair_id, OLD.vlan_id, OLD.family, OLD.kind, OLD.name, OLD.short_name, OLD.router_id, OLD.peering_ip, OLD.asn, OLD.software, OLD.software_version, OLD.os, OLD.os_version, OLD.mgmt_host, OLD.looking_glass_url, OLD.looking_glass_access, OLD.quarantine, OLD.large_communities, OLD.rpki, OLD.pass_well_known, OLD.skip_md5)
  IS NOT (NEW.handle, NEW.pair_id, NEW.vlan_id, NEW.family, NEW.kind, NEW.name, NEW.short_name, NEW.router_id, NEW.peering_ip, NEW.asn, NEW.software, NEW.software_version, NEW.os, NEW.os_version, NEW.mgmt_host, NEW.looking_glass_url, NEW.looking_glass_access, NEW.quarantine, NEW.large_communities, NEW.rpki, NEW.pass_well_known, NEW.skip_md5)
BEGIN UPDATE routers SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER irr_sources_version AFTER UPDATE OF host, sources, notes ON irr_sources
WHEN (OLD.host, OLD.sources, OLD.notes)
  IS NOT (NEW.host, NEW.sources, NEW.notes)
BEGIN UPDATE irr_sources SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER contacts_version AFTER UPDATE OF member_id, name, position, email, phone, mobile, notes ON contacts
WHEN (OLD.member_id, OLD.name, OLD.position, OLD.email, OLD.phone, OLD.mobile, OLD.notes)
  IS NOT (NEW.member_id, NEW.name, NEW.position, NEW.email, NEW.phone, NEW.mobile, NEW.notes)
BEGIN UPDATE contacts SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER contact_groups_version AFTER UPDATE OF name, kind, description, active, max_per_member ON contact_groups
WHEN (OLD.name, OLD.kind, OLD.description, OLD.active, OLD.max_per_member)
  IS NOT (NEW.name, NEW.kind, NEW.description, NEW.active, NEW.max_per_member)
BEGIN UPDATE contact_groups SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER tags_version AFTER UPDATE OF slug, label, description, internal ON tags
WHEN (OLD.slug, OLD.label, OLD.description, OLD.internal)
  IS NOT (NEW.slug, NEW.label, NEW.description, NEW.internal)
BEGIN UPDATE tags SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER member_notes_version AFTER UPDATE OF title, body, internal, pinned ON member_notes
WHEN (OLD.title, OLD.body, OLD.internal, OLD.pinned)
  IS NOT (NEW.title, NEW.body, NEW.internal, NEW.pinned)
BEGIN UPDATE member_notes SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER documents_version AFTER UPDATE OF member_id, folder_id, name, description, min_role ON documents
WHEN (OLD.member_id, OLD.folder_id, OLD.name, OLD.description, OLD.min_role)
  IS NOT (NEW.member_id, NEW.folder_id, NEW.name, NEW.description, NEW.min_role)
BEGIN UPDATE documents SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER document_folders_version AFTER UPDATE OF member_id, parent_id, name, description ON document_folders
WHEN (OLD.member_id, OLD.parent_id, OLD.name, OLD.description)
  IS NOT (NEW.member_id, NEW.parent_id, NEW.name, NEW.description)
BEGIN UPDATE document_folders SET version = version + 1 WHERE id = NEW.id; END;
CREATE TRIGGER settings_version AFTER UPDATE OF value ON settings
WHEN OLD.value IS NOT NEW.value
BEGIN UPDATE settings SET version = version + 1 WHERE key = NEW.key; END;
-- Of the preferences only the language stands on the form of an account.
CREATE TRIGGER users_version AFTER UPDATE OF username, name, email, phone, disabled, default_member_id, prefs ON users
WHEN (OLD.username, OLD.name, OLD.email, OLD.phone, OLD.disabled, OLD.default_member_id, json_extract(OLD.prefs, '$.language'))
  IS NOT (NEW.username, NEW.name, NEW.email, NEW.phone, NEW.disabled, NEW.default_member_id, json_extract(NEW.prefs, '$.language'))
BEGIN UPDATE users SET version = version + 1 WHERE id = NEW.id; END;

-- Parts of a record count for the whole. ----------------------------------------

CREATE TRIGGER port_links_added AFTER INSERT ON port_links BEGIN UPDATE ports SET version = version + 1 WHERE id = NEW.port_id; END;
CREATE TRIGGER port_links_removed AFTER DELETE ON port_links BEGIN UPDATE ports SET version = version + 1 WHERE id = OLD.port_id; END;
CREATE TRIGGER port_links_version AFTER UPDATE OF port_id, switch_port_id, fanout_link_id, state, speed_mbps, rate_limit_mbps, duplex, autoneg, notes ON port_links
WHEN (OLD.port_id, OLD.switch_port_id, OLD.fanout_link_id, OLD.state, OLD.speed_mbps, OLD.rate_limit_mbps, OLD.duplex, OLD.autoneg, OLD.notes)
  IS NOT (NEW.port_id, NEW.switch_port_id, NEW.fanout_link_id, NEW.state, NEW.speed_mbps, NEW.rate_limit_mbps, NEW.duplex, NEW.autoneg, NEW.notes)
BEGIN UPDATE ports SET version = version + 1 WHERE id IN (OLD.port_id, NEW.port_id); END;
CREATE TRIGGER port_vlans_added AFTER INSERT ON port_vlans BEGIN UPDATE ports SET version = version + 1 WHERE id = NEW.port_id; END;
CREATE TRIGGER port_vlans_removed AFTER DELETE ON port_vlans BEGIN UPDATE ports SET version = version + 1 WHERE id = OLD.port_id; END;
CREATE TRIGGER port_vlans_version AFTER UPDATE OF port_id, vlan_id, ipv4_enabled, ipv4_id, ipv4_hostname, ipv4_md5_enc, ipv4_max_prefixes, ipv4_ping, ipv4_monitor_bgp, ipv6_enabled, ipv6_id, ipv6_hostname, ipv6_md5_enc, ipv6_max_prefixes, ipv6_ping, ipv6_monitor_bgp, rs_client, irr_filter, allow_more_specifics, as112_client, multicast, busy_host, notes ON port_vlans
WHEN (OLD.port_id, OLD.vlan_id, OLD.ipv4_enabled, OLD.ipv4_id, OLD.ipv4_hostname, OLD.ipv4_md5_enc, OLD.ipv4_max_prefixes, OLD.ipv4_ping, OLD.ipv4_monitor_bgp, OLD.ipv6_enabled, OLD.ipv6_id, OLD.ipv6_hostname, OLD.ipv6_md5_enc, OLD.ipv6_max_prefixes, OLD.ipv6_ping, OLD.ipv6_monitor_bgp, OLD.rs_client, OLD.irr_filter, OLD.allow_more_specifics, OLD.as112_client, OLD.multicast, OLD.busy_host, OLD.notes)
  IS NOT (NEW.port_id, NEW.vlan_id, NEW.ipv4_enabled, NEW.ipv4_id, NEW.ipv4_hostname, NEW.ipv4_md5_enc, NEW.ipv4_max_prefixes, NEW.ipv4_ping, NEW.ipv4_monitor_bgp, NEW.ipv6_enabled, NEW.ipv6_id, NEW.ipv6_hostname, NEW.ipv6_md5_enc, NEW.ipv6_max_prefixes, NEW.ipv6_ping, NEW.ipv6_monitor_bgp, NEW.rs_client, NEW.irr_filter, NEW.allow_more_specifics, NEW.as112_client, NEW.multicast, NEW.busy_host, NEW.notes)
BEGIN UPDATE ports SET version = version + 1 WHERE id IN (OLD.port_id, NEW.port_id); END;
CREATE TRIGGER sflow_targets_added AFTER INSERT ON sflow_targets BEGIN UPDATE ports SET version = version + 1 WHERE id = NEW.port_id; END;
CREATE TRIGGER sflow_targets_removed AFTER DELETE ON sflow_targets BEGIN UPDATE ports SET version = version + 1 WHERE id = OLD.port_id; END;
CREATE TRIGGER sflow_targets_version AFTER UPDATE OF port_id, ip, udp_port ON sflow_targets
WHEN (OLD.port_id, OLD.ip, OLD.udp_port)
  IS NOT (NEW.port_id, NEW.ip, NEW.udp_port)
BEGIN UPDATE ports SET version = version + 1 WHERE id IN (OLD.port_id, NEW.port_id); END;
CREATE TRIGGER subnets_added AFTER INSERT ON subnets BEGIN UPDATE vlans SET version = version + 1 WHERE id = NEW.vlan_id; END;
CREATE TRIGGER subnets_removed AFTER DELETE ON subnets BEGIN UPDATE vlans SET version = version + 1 WHERE id = OLD.vlan_id; END;
CREATE TRIGGER subnets_version AFTER UPDATE OF vlan_id, family, prefix ON subnets
WHEN (OLD.vlan_id, OLD.family, OLD.prefix)
  IS NOT (NEW.vlan_id, NEW.family, NEW.prefix)
BEGIN UPDATE vlans SET version = version + 1 WHERE id IN (OLD.vlan_id, NEW.vlan_id); END;
CREATE TRIGGER core_links_added AFTER INSERT ON core_links BEGIN UPDATE core_bundles SET version = version + 1 WHERE id = NEW.bundle_id; END;
CREATE TRIGGER core_links_removed AFTER DELETE ON core_links BEGIN UPDATE core_bundles SET version = version + 1 WHERE id = OLD.bundle_id; END;
CREATE TRIGGER core_links_version AFTER UPDATE OF bundle_id, link_a_id, link_b_id, enabled, bfd, subnet ON core_links
WHEN (OLD.bundle_id, OLD.link_a_id, OLD.link_b_id, OLD.enabled, OLD.bfd, OLD.subnet)
  IS NOT (NEW.bundle_id, NEW.link_a_id, NEW.link_b_id, NEW.enabled, NEW.bfd, NEW.subnet)
BEGIN UPDATE core_bundles SET version = version + 1 WHERE id IN (OLD.bundle_id, NEW.bundle_id); END;
CREATE TRIGGER contact_group_members_added AFTER INSERT ON contact_group_members BEGIN UPDATE contacts SET version = version + 1 WHERE id = NEW.contact_id; END;
CREATE TRIGGER contact_group_members_removed AFTER DELETE ON contact_group_members BEGIN UPDATE contacts SET version = version + 1 WHERE id = OLD.contact_id; END;
CREATE TRIGGER contact_group_members_version AFTER UPDATE OF contact_id, group_id ON contact_group_members
WHEN (OLD.contact_id, OLD.group_id)
  IS NOT (NEW.contact_id, NEW.group_id)
BEGIN UPDATE contacts SET version = version + 1 WHERE id IN (OLD.contact_id, NEW.contact_id); END;
CREATE TRIGGER member_tags_added AFTER INSERT ON member_tags BEGIN UPDATE members SET version = version + 1 WHERE id = NEW.member_id; END;
CREATE TRIGGER member_tags_removed AFTER DELETE ON member_tags BEGIN UPDATE members SET version = version + 1 WHERE id = OLD.member_id; END;
CREATE TRIGGER member_tags_version AFTER UPDATE OF member_id, tag_id ON member_tags
WHEN (OLD.member_id, OLD.tag_id)
  IS NOT (NEW.member_id, NEW.tag_id)
BEGIN UPDATE members SET version = version + 1 WHERE id IN (OLD.member_id, NEW.member_id); END;
-- MAC addresses are added and removed, never edited. When their VLAN service goes
-- first, that has already counted.
CREATE TRIGGER port_macs_added AFTER INSERT ON port_macs BEGIN UPDATE ports SET version = version + 1 WHERE id = (SELECT port_id FROM port_vlans WHERE id = NEW.port_vlan_id); END;
CREATE TRIGGER port_macs_removed AFTER DELETE ON port_macs BEGIN UPDATE ports SET version = version + 1 WHERE id = (SELECT port_id FROM port_vlans WHERE id = OLD.port_vlan_id); END;
-- The form of a core link also shows the speed of its links and who owns them.
CREATE TRIGGER port_links_core_version AFTER UPDATE OF switch_port_id, speed_mbps, duplex, autoneg ON port_links
WHEN (OLD.switch_port_id, OLD.speed_mbps, OLD.duplex, OLD.autoneg) IS NOT (NEW.switch_port_id, NEW.speed_mbps, NEW.duplex, NEW.autoneg)
BEGIN UPDATE core_bundles SET version = version + 1 WHERE id IN (SELECT bundle_id FROM core_links WHERE link_a_id = NEW.id OR link_b_id = NEW.id); END;
CREATE TRIGGER ports_core_version AFTER UPDATE OF member_id ON ports WHEN OLD.member_id <> NEW.member_id
BEGIN UPDATE core_bundles SET version = version + 1 WHERE id IN (SELECT c.bundle_id FROM port_links l JOIN core_links c ON c.link_a_id = l.id OR c.link_b_id = l.id WHERE l.port_id = NEW.id); END;
