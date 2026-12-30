-- +goose Up
CREATE TABLE IF NOT EXISTS packet_ethernets (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	eth_dst_mac FixedString(6) COMMENT 'the destination MAC address of the ethernet frame',
	eth_src_mac FixedString(6) COMMENT 'the source MAC address of the ethernet frame',
	eth_type UInt16 COMMENT 'the ethernet type of the frame, identifying the upper layer protocol' CODEC(ZSTD(3)),
	eth_length UInt16 COMMENT 'the data length of the ethernet frame in bytes' CODEC(ZSTD(3)),
	INDEX idx_packet_ethernets_id id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	eth_src_mac,
	eth_dst_mac,
	eth_type,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_linux_slls (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	sll_packet_type UInt16 COMMENT 'the packet type of the Linux SLL header' CODEC(ZSTD(3)),
	sll_addr_len UInt16 COMMENT 'the link layer address length of the Linux SLL header' CODEC(ZSTD(3)),
	sll_addr String COMMENT 'the link layer address of the Linux SLL header' CODEC(ZSTD(3)),
	sll_addr_type UInt16 COMMENT 'the link layer address type of the Linux SLL header' CODEC(ZSTD(3)),
	sll_protocol UInt16 COMMENT 'the upper layer protocol type of the Linux SLL header' CODEC(ZSTD(3)),
	INDEX idx_packet_linux_slls_id id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	link_type,
	sll_packet_type,
	sll_protocol,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_linux_sll2s (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	sll2_protocol_type UInt16 COMMENT 'the upper layer protocol type of the Linux SLL2 header' CODEC(ZSTD(3)),
	sll2_interface_index UInt32 COMMENT 'the capture interface index of the Linux SLL2 header' CODEC(ZSTD(3)),
	sll2_arp_hardware_type UInt16 COMMENT 'the ARP hardware type of the Linux SLL2 header' CODEC(ZSTD(3)),
	sll2_packet_type UInt8 COMMENT 'the packet type of the Linux SLL2 header' CODEC(ZSTD(3)),
	sll2_addr_length UInt8 COMMENT 'the link layer address length of the Linux SLL2 header' CODEC(ZSTD(3)),
	sll2_addr String COMMENT 'the link layer address of the Linux SLL2 header' CODEC(ZSTD(3)),
	INDEX idx_packet_linux_sll2s_id id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	link_type,
	sll2_protocol_type,
	sll2_interface_index,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_ppps (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	ppp_type UInt16 COMMENT 'the PPP protocol type identifying the upper layer protocol' CODEC(ZSTD(3)),
	ppp_has_pptp_header Bool COMMENT 'whether the PPP frame carries the 0xff03 HDLC address and control prefix',
	INDEX idx_packet_ppps_id id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	link_type,
	ppp_type,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_dot11s (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	dot11_type UInt8 COMMENT 'the frame type and subtype of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_proto UInt8 COMMENT 'the protocol version of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_flags UInt8 COMMENT 'the flags of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_duration_id UInt16 COMMENT 'the duration or association id of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_address_1 String COMMENT 'the receiver address of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_address_2 String COMMENT 'the transmitter address of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_address_3 String COMMENT 'the third address of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_address_4 String COMMENT 'the fourth address of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_sequence_number UInt16 COMMENT 'the sequence number of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_fragment_number UInt16 COMMENT 'the fragment number of the 802.11 frame' CODEC(ZSTD(3)),
	dot11_has_qos Bool COMMENT 'whether the 802.11 frame carries a QoS control field',
	dot11_qos_tid UInt8 COMMENT 'the traffic identifier of the 802.11 QoS control field' CODEC(ZSTD(3)),
	dot11_qos_eosp Bool COMMENT 'the end of service period flag of the 802.11 QoS control field',
	dot11_qos_ack_policy UInt8 COMMENT 'the acknowledgement policy of the 802.11 QoS control field' CODEC(ZSTD(3)),
	dot11_qos_txop UInt8 COMMENT 'the transmission opportunity limit of the 802.11 QoS control field' CODEC(ZSTD(3)),
	INDEX idx_packet_dot11s_id id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	link_type,
	dot11_address_1,
	dot11_address_2,
	dot11_type,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_ipv4 (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	link_1 String COMMENT 'link slot 1; meaning determined by link_type' CODEC(ZSTD(3)),
	link_2 String COMMENT 'link slot 2; meaning determined by link_type' CODEC(ZSTD(3)),
	link_3 String COMMENT 'link slot 3; meaning determined by link_type' CODEC(ZSTD(3)),
	link_4 String COMMENT 'link slot 4; meaning determined by link_type' CODEC(ZSTD(3)),
	link_5 String COMMENT 'link slot 5; meaning determined by link_type' CODEC(ZSTD(3)),
	link_6 String COMMENT 'link slot 6; meaning determined by link_type' CODEC(ZSTD(3)),
	link_7 String COMMENT 'link slot 7; meaning determined by link_type' CODEC(ZSTD(3)),
	link_8 String COMMENT 'link slot 8; meaning determined by link_type' CODEC(ZSTD(3)),
	link_9 String COMMENT 'link slot 9; meaning determined by link_type' CODEC(ZSTD(3)),
	link_10 String COMMENT 'link slot 10; meaning determined by link_type' CODEC(ZSTD(3)),
	link_11 String COMMENT 'link slot 11; meaning determined by link_type' CODEC(ZSTD(3)),
	link_12 String COMMENT 'link slot 12; meaning determined by link_type' CODEC(ZSTD(3)),
	link_13 String COMMENT 'link slot 13; meaning determined by link_type' CODEC(ZSTD(3)),
	link_14 String COMMENT 'link slot 14; meaning determined by link_type' CODEC(ZSTD(3)),
	link_15 String COMMENT 'link slot 15; meaning determined by link_type' CODEC(ZSTD(3)),
	link_16 String COMMENT 'link slot 16; meaning determined by link_type' CODEC(ZSTD(3)),
	payload String COMMENT 'the payload of the packet' CODEC(ZSTD(3)),
	ipv4_version UInt8 COMMENT 'the version of the IPv4 protocol, always 4' CODEC(ZSTD(3)),
	ipv4_ihl UInt8 COMMENT 'the internet header length of the IPv4 header in 32-bit words' CODEC(ZSTD(3)),
	ipv4_tos UInt8 COMMENT 'the type of service of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_length UInt16 COMMENT 'the total length of the IPv4 packet including the header and data' CODEC(ZSTD(3)),
	ipv4_id UInt16 COMMENT 'the identification of the IPv4 packet for fragment reassembly' CODEC(ZSTD(3)),
	ipv4_flags UInt8 COMMENT 'the flags of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_frag_offset UInt16 COMMENT 'the fragment offset of the IPv4 packet in 8-byte units' CODEC(ZSTD(3)),
	ipv4_ttl UInt8 COMMENT 'the time to live of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_ip_protocol UInt8 COMMENT 'the upper layer protocol of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_checksum UInt16 COMMENT 'the header checksum of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_src IPv4 COMMENT 'the source IPv4 address',
	ipv4_dst IPv4 COMMENT 'the destination IPv4 address',
	ipv4_options String COMMENT 'the options of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_padding String COMMENT 'the padding bytes of the IPv4 header' CODEC(ZSTD(3)),
	INDEX idx_packet_ipv4_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_packet_ipv4_link_1 link_1 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_link_2 link_2 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_link_3 link_3 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_link_4 link_4 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_link_5 link_5 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_link_6 link_6 TYPE bloom_filter(0.02) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	link_type,
	ipv4_src,
	ipv4_dst,
	ipv4_ip_protocol,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_ipv6 (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	link_1 String COMMENT 'link slot 1; meaning determined by link_type' CODEC(ZSTD(3)),
	link_2 String COMMENT 'link slot 2; meaning determined by link_type' CODEC(ZSTD(3)),
	link_3 String COMMENT 'link slot 3; meaning determined by link_type' CODEC(ZSTD(3)),
	link_4 String COMMENT 'link slot 4; meaning determined by link_type' CODEC(ZSTD(3)),
	link_5 String COMMENT 'link slot 5; meaning determined by link_type' CODEC(ZSTD(3)),
	link_6 String COMMENT 'link slot 6; meaning determined by link_type' CODEC(ZSTD(3)),
	link_7 String COMMENT 'link slot 7; meaning determined by link_type' CODEC(ZSTD(3)),
	link_8 String COMMENT 'link slot 8; meaning determined by link_type' CODEC(ZSTD(3)),
	link_9 String COMMENT 'link slot 9; meaning determined by link_type' CODEC(ZSTD(3)),
	link_10 String COMMENT 'link slot 10; meaning determined by link_type' CODEC(ZSTD(3)),
	link_11 String COMMENT 'link slot 11; meaning determined by link_type' CODEC(ZSTD(3)),
	link_12 String COMMENT 'link slot 12; meaning determined by link_type' CODEC(ZSTD(3)),
	link_13 String COMMENT 'link slot 13; meaning determined by link_type' CODEC(ZSTD(3)),
	link_14 String COMMENT 'link slot 14; meaning determined by link_type' CODEC(ZSTD(3)),
	link_15 String COMMENT 'link slot 15; meaning determined by link_type' CODEC(ZSTD(3)),
	link_16 String COMMENT 'link slot 16; meaning determined by link_type' CODEC(ZSTD(3)),
	payload String COMMENT 'the payload of the packet' CODEC(ZSTD(3)),
	ipv6_version UInt8 COMMENT 'the version of the IPv6 protocol, always 6' CODEC(ZSTD(3)),
	ipv6_traffic_class UInt8 COMMENT 'the traffic class of the IPv6 header for QoS' CODEC(ZSTD(3)),
	ipv6_flow_label UInt32 COMMENT 'the flow label of the IPv6 header identifying packets of the same flow' CODEC(ZSTD(3)),
	ipv6_length UInt16 COMMENT 'the payload length of the IPv6 packet excluding the base header' CODEC(ZSTD(3)),
	ipv6_next_header UInt8 COMMENT 'the next header type following the IPv6 base header' CODEC(ZSTD(3)),
	ipv6_hop_limit UInt8 COMMENT 'the hop limit of the IPv6 packet' CODEC(ZSTD(3)),
	ipv6_src IPv6 COMMENT 'the source IPv6 address',
	ipv6_dst IPv6 COMMENT 'the destination IPv6 address',
	ipv6_hop_by_hop String COMMENT 'the hop-by-hop options extension header of the IPv6 packet' CODEC(ZSTD(3)),
	ipv6_last_header UInt8 COMMENT 'the last header type of the IPv6 packet, usually the transport layer protocol' CODEC(ZSTD(3)),
	INDEX idx_packet_ipv6_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_packet_ipv6_link_1 link_1 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_link_2 link_2 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_link_3 link_3 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_link_4 link_4 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_link_5 link_5 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_link_6 link_6 TYPE bloom_filter(0.02) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	link_type,
	ipv6_src,
	ipv6_dst,
	ipv6_flow_label,
	ipv6_last_header,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_ipv4_tcps (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	link_1 String COMMENT 'link slot 1; meaning determined by link_type' CODEC(ZSTD(3)),
	link_2 String COMMENT 'link slot 2; meaning determined by link_type' CODEC(ZSTD(3)),
	link_3 String COMMENT 'link slot 3; meaning determined by link_type' CODEC(ZSTD(3)),
	link_4 String COMMENT 'link slot 4; meaning determined by link_type' CODEC(ZSTD(3)),
	link_5 String COMMENT 'link slot 5; meaning determined by link_type' CODEC(ZSTD(3)),
	link_6 String COMMENT 'link slot 6; meaning determined by link_type' CODEC(ZSTD(3)),
	link_7 String COMMENT 'link slot 7; meaning determined by link_type' CODEC(ZSTD(3)),
	link_8 String COMMENT 'link slot 8; meaning determined by link_type' CODEC(ZSTD(3)),
	link_9 String COMMENT 'link slot 9; meaning determined by link_type' CODEC(ZSTD(3)),
	link_10 String COMMENT 'link slot 10; meaning determined by link_type' CODEC(ZSTD(3)),
	link_11 String COMMENT 'link slot 11; meaning determined by link_type' CODEC(ZSTD(3)),
	link_12 String COMMENT 'link slot 12; meaning determined by link_type' CODEC(ZSTD(3)),
	link_13 String COMMENT 'link slot 13; meaning determined by link_type' CODEC(ZSTD(3)),
	link_14 String COMMENT 'link slot 14; meaning determined by link_type' CODEC(ZSTD(3)),
	link_15 String COMMENT 'link slot 15; meaning determined by link_type' CODEC(ZSTD(3)),
	link_16 String COMMENT 'link slot 16; meaning determined by link_type' CODEC(ZSTD(3)),
	payload String COMMENT 'the payload of the packet' CODEC(ZSTD(3)),
	ipv4_version UInt8 COMMENT 'the version of the IPv4 protocol, always 4' CODEC(ZSTD(3)),
	ipv4_ihl UInt8 COMMENT 'the internet header length of the IPv4 header in 32-bit words' CODEC(ZSTD(3)),
	ipv4_tos UInt8 COMMENT 'the type of service of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_length UInt16 COMMENT 'the total length of the IPv4 packet including the header and data' CODEC(ZSTD(3)),
	ipv4_id UInt16 COMMENT 'the identification of the IPv4 packet for fragment reassembly' CODEC(ZSTD(3)),
	ipv4_flags UInt8 COMMENT 'the flags of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_frag_offset UInt16 COMMENT 'the fragment offset of the IPv4 packet in 8-byte units' CODEC(ZSTD(3)),
	ipv4_ttl UInt8 COMMENT 'the time to live of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_ip_protocol UInt8 COMMENT 'the upper layer protocol of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_checksum UInt16 COMMENT 'the header checksum of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_src IPv4 COMMENT 'the source IPv4 address',
	ipv4_dst IPv4 COMMENT 'the destination IPv4 address',
	ipv4_options String COMMENT 'the options of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_padding String COMMENT 'the padding bytes of the IPv4 header' CODEC(ZSTD(3)),
	tcp_stream_id FixedString(16) COMMENT 'the stream id of the TCP connection' CODEC(ZSTD(3)),
	tcp_src_port UInt16 COMMENT 'the source port of the TCP header' CODEC(ZSTD(3)),
	tcp_dst_port UInt16 COMMENT 'the destination port of the TCP header' CODEC(ZSTD(3)),
	tcp_seq UInt32 COMMENT 'the sequence number of the TCP header' CODEC(ZSTD(3)),
	tcp_ack UInt32 COMMENT 'the acknowledgment number of the TCP header' CODEC(ZSTD(3)),
	tcp_data_offset UInt8 COMMENT 'the data offset of the TCP header in 32-bit words' CODEC(ZSTD(3)),
	tcp_bit_fin Bool COMMENT 'the FIN flag of the TCP header',
	tcp_bit_syn Bool COMMENT 'the SYN flag of the TCP header',
	tcp_bit_rst Bool COMMENT 'the RST flag of the TCP header',
	tcp_bit_psh Bool COMMENT 'the PSH flag of the TCP header',
	tcp_bit_ack Bool COMMENT 'the ACK flag of the TCP header',
	tcp_bit_urg Bool COMMENT 'the URG flag of the TCP header',
	tcp_bit_ece Bool COMMENT 'the ECE flag of the TCP header',
	tcp_bit_cwr Bool COMMENT 'the CWR flag of the TCP header',
	tcp_bit_ns Bool COMMENT 'the NS flag of the TCP header',
	tcp_window UInt16 COMMENT 'the window size of the TCP header' CODEC(ZSTD(3)),
	tcp_checksum UInt16 COMMENT 'the checksum of the TCP header' CODEC(ZSTD(3)),
	tcp_urgent UInt16 COMMENT 'the urgent pointer of the TCP header' CODEC(ZSTD(3)),
	tcp_options String COMMENT 'the options of the TCP header' CODEC(ZSTD(3)),
	fp_os String COMMENT 'the passive fingerprint guessed OS of the packet sender' CODEC(ZSTD(3)),
	fp_os_quality Float64 COMMENT 'the match quality of the guessed OS fingerprint' CODEC(ZSTD(3)),
	fp_sig String COMMENT 'the passive fingerprint signature of the packet sender' CODEC(ZSTD(3)),
	fp_mtu UInt16 COMMENT 'the MTU derived from the passive fingerprint' CODEC(ZSTD(3)),
	INDEX idx_ipv4_tcps_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_ipv4_tcps_session_id session_id TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_ipv4_src ipv4_src TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_ipv4_dst ipv4_dst TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_tcp_src_port tcp_src_port TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_tcp_dst_port tcp_dst_port TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_link_1 link_1 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_link_2 link_2 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_link_3 link_3 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_link_4 link_4 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_link_5 link_5 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv4_tcps_link_6 link_6 TYPE bloom_filter(0.02) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	timestamp,
	tenant,
	link_type,
	tcp_stream_id,
	ipv4_ip_protocol,
	tcp_seq
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_ipv6_tcps (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	link_1 String COMMENT 'link slot 1; meaning determined by link_type' CODEC(ZSTD(3)),
	link_2 String COMMENT 'link slot 2; meaning determined by link_type' CODEC(ZSTD(3)),
	link_3 String COMMENT 'link slot 3; meaning determined by link_type' CODEC(ZSTD(3)),
	link_4 String COMMENT 'link slot 4; meaning determined by link_type' CODEC(ZSTD(3)),
	link_5 String COMMENT 'link slot 5; meaning determined by link_type' CODEC(ZSTD(3)),
	link_6 String COMMENT 'link slot 6; meaning determined by link_type' CODEC(ZSTD(3)),
	link_7 String COMMENT 'link slot 7; meaning determined by link_type' CODEC(ZSTD(3)),
	link_8 String COMMENT 'link slot 8; meaning determined by link_type' CODEC(ZSTD(3)),
	link_9 String COMMENT 'link slot 9; meaning determined by link_type' CODEC(ZSTD(3)),
	link_10 String COMMENT 'link slot 10; meaning determined by link_type' CODEC(ZSTD(3)),
	link_11 String COMMENT 'link slot 11; meaning determined by link_type' CODEC(ZSTD(3)),
	link_12 String COMMENT 'link slot 12; meaning determined by link_type' CODEC(ZSTD(3)),
	link_13 String COMMENT 'link slot 13; meaning determined by link_type' CODEC(ZSTD(3)),
	link_14 String COMMENT 'link slot 14; meaning determined by link_type' CODEC(ZSTD(3)),
	link_15 String COMMENT 'link slot 15; meaning determined by link_type' CODEC(ZSTD(3)),
	link_16 String COMMENT 'link slot 16; meaning determined by link_type' CODEC(ZSTD(3)),
	payload String COMMENT 'the payload of the packet' CODEC(ZSTD(3)),
	ipv6_version UInt8 COMMENT 'the version of the IPv6 protocol, always 6' CODEC(ZSTD(3)),
	ipv6_traffic_class UInt8 COMMENT 'the traffic class of the IPv6 header for QoS' CODEC(ZSTD(3)),
	ipv6_flow_label UInt32 COMMENT 'the flow label of the IPv6 header identifying packets of the same flow' CODEC(ZSTD(3)),
	ipv6_length UInt16 COMMENT 'the payload length of the IPv6 packet excluding the base header' CODEC(ZSTD(3)),
	ipv6_next_header UInt8 COMMENT 'the next header type following the IPv6 base header' CODEC(ZSTD(3)),
	ipv6_hop_limit UInt8 COMMENT 'the hop limit of the IPv6 packet' CODEC(ZSTD(3)),
	ipv6_src IPv6 COMMENT 'the source IPv6 address',
	ipv6_dst IPv6 COMMENT 'the destination IPv6 address',
	ipv6_hop_by_hop String COMMENT 'the hop-by-hop options extension header of the IPv6 packet' CODEC(ZSTD(3)),
	ipv6_last_header UInt8 COMMENT 'the last header type of the IPv6 packet, usually the transport layer protocol' CODEC(ZSTD(3)),
	tcp_stream_id FixedString(16) COMMENT 'the stream id of the TCP connection' CODEC(ZSTD(3)),
	tcp_src_port UInt16 COMMENT 'the source port of the TCP header' CODEC(ZSTD(3)),
	tcp_dst_port UInt16 COMMENT 'the destination port of the TCP header' CODEC(ZSTD(3)),
	tcp_seq UInt32 COMMENT 'the sequence number of the TCP header' CODEC(ZSTD(3)),
	tcp_ack UInt32 COMMENT 'the acknowledgment number of the TCP header' CODEC(ZSTD(3)),
	tcp_data_offset UInt8 COMMENT 'the data offset of the TCP header in 32-bit words' CODEC(ZSTD(3)),
	tcp_bit_fin Bool COMMENT 'the FIN flag of the TCP header',
	tcp_bit_syn Bool COMMENT 'the SYN flag of the TCP header',
	tcp_bit_rst Bool COMMENT 'the RST flag of the TCP header',
	tcp_bit_psh Bool COMMENT 'the PSH flag of the TCP header',
	tcp_bit_ack Bool COMMENT 'the ACK flag of the TCP header',
	tcp_bit_urg Bool COMMENT 'the URG flag of the TCP header',
	tcp_bit_ece Bool COMMENT 'the ECE flag of the TCP header',
	tcp_bit_cwr Bool COMMENT 'the CWR flag of the TCP header',
	tcp_bit_ns Bool COMMENT 'the NS flag of the TCP header',
	tcp_window UInt16 COMMENT 'the window size of the TCP header' CODEC(ZSTD(3)),
	tcp_checksum UInt16 COMMENT 'the checksum of the TCP header' CODEC(ZSTD(3)),
	tcp_urgent UInt16 COMMENT 'the urgent pointer of the TCP header' CODEC(ZSTD(3)),
	tcp_options String COMMENT 'the options of the TCP header' CODEC(ZSTD(3)),
	fp_os String COMMENT 'the passive fingerprint guessed OS of the packet sender' CODEC(ZSTD(3)),
	fp_os_quality Float64 COMMENT 'the match quality of the guessed OS fingerprint' CODEC(ZSTD(3)),
	fp_sig String COMMENT 'the passive fingerprint signature of the packet sender' CODEC(ZSTD(3)),
	fp_mtu UInt16 COMMENT 'the MTU derived from the passive fingerprint' CODEC(ZSTD(3)),
	INDEX idx_ipv6_tcps_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_ipv6_tcps_session_id session_id TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_ipv6_src ipv6_src TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_ipv6_dst ipv6_dst TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_tcp_src_port tcp_src_port TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_tcp_dst_port tcp_dst_port TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_link_1 link_1 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_link_2 link_2 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_link_3 link_3 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_link_4 link_4 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_link_5 link_5 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_ipv6_tcps_link_6 link_6 TYPE bloom_filter(0.02) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	timestamp,
	tenant,
	link_type,
	tcp_stream_id,
	ipv6_flow_label,
	ipv6_last_header,
	tcp_seq
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_ipv4_udps (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	link_1 String COMMENT 'link slot 1; meaning determined by link_type' CODEC(ZSTD(3)),
	link_2 String COMMENT 'link slot 2; meaning determined by link_type' CODEC(ZSTD(3)),
	link_3 String COMMENT 'link slot 3; meaning determined by link_type' CODEC(ZSTD(3)),
	link_4 String COMMENT 'link slot 4; meaning determined by link_type' CODEC(ZSTD(3)),
	link_5 String COMMENT 'link slot 5; meaning determined by link_type' CODEC(ZSTD(3)),
	link_6 String COMMENT 'link slot 6; meaning determined by link_type' CODEC(ZSTD(3)),
	link_7 String COMMENT 'link slot 7; meaning determined by link_type' CODEC(ZSTD(3)),
	link_8 String COMMENT 'link slot 8; meaning determined by link_type' CODEC(ZSTD(3)),
	link_9 String COMMENT 'link slot 9; meaning determined by link_type' CODEC(ZSTD(3)),
	link_10 String COMMENT 'link slot 10; meaning determined by link_type' CODEC(ZSTD(3)),
	link_11 String COMMENT 'link slot 11; meaning determined by link_type' CODEC(ZSTD(3)),
	link_12 String COMMENT 'link slot 12; meaning determined by link_type' CODEC(ZSTD(3)),
	link_13 String COMMENT 'link slot 13; meaning determined by link_type' CODEC(ZSTD(3)),
	link_14 String COMMENT 'link slot 14; meaning determined by link_type' CODEC(ZSTD(3)),
	link_15 String COMMENT 'link slot 15; meaning determined by link_type' CODEC(ZSTD(3)),
	link_16 String COMMENT 'link slot 16; meaning determined by link_type' CODEC(ZSTD(3)),
	payload String COMMENT 'the payload of the packet' CODEC(ZSTD(3)),
	ipv4_version UInt8 COMMENT 'the version of the IPv4 protocol, always 4' CODEC(ZSTD(3)),
	ipv4_ihl UInt8 COMMENT 'the internet header length of the IPv4 header in 32-bit words' CODEC(ZSTD(3)),
	ipv4_tos UInt8 COMMENT 'the type of service of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_length UInt16 COMMENT 'the total length of the IPv4 packet including the header and data' CODEC(ZSTD(3)),
	ipv4_id UInt16 COMMENT 'the identification of the IPv4 packet for fragment reassembly' CODEC(ZSTD(3)),
	ipv4_flags UInt8 COMMENT 'the flags of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_frag_offset UInt16 COMMENT 'the fragment offset of the IPv4 packet in 8-byte units' CODEC(ZSTD(3)),
	ipv4_ttl UInt8 COMMENT 'the time to live of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_ip_protocol UInt8 COMMENT 'the upper layer protocol of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_checksum UInt16 COMMENT 'the header checksum of the IPv4 packet' CODEC(ZSTD(3)),
	ipv4_src IPv4 COMMENT 'the source IPv4 address',
	ipv4_dst IPv4 COMMENT 'the destination IPv4 address',
	ipv4_options String COMMENT 'the options of the IPv4 header' CODEC(ZSTD(3)),
	ipv4_padding String COMMENT 'the padding bytes of the IPv4 header' CODEC(ZSTD(3)),
	udp_stream_id FixedString(16) COMMENT 'the stream id of the UDP flow' CODEC(ZSTD(3)),
	udp_src_port UInt16 COMMENT 'the source port of the UDP header' CODEC(ZSTD(3)),
	udp_dst_port UInt16 COMMENT 'the destination port of the UDP header' CODEC(ZSTD(3)),
	udp_length UInt16 COMMENT 'the total length of the UDP datagram including the header and data' CODEC(ZSTD(3)),
	udp_checksum UInt16 COMMENT 'the checksum of the UDP header' CODEC(ZSTD(3)),
	INDEX idx_packet_ipv4_udps_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_packet_ipv4_udps_link_1 link_1 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_udps_link_2 link_2 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_udps_link_3 link_3 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_udps_link_4 link_4 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_udps_link_5 link_5 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv4_udps_link_6 link_6 TYPE bloom_filter(0.02) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	timestamp,
	tenant,
	link_type,
	udp_stream_id,
	ipv4_ip_protocol
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS packet_ipv6_udps (
	id UUID COMMENT 'the globally unique id of the row' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the packet belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the packet' CODEC(ZSTD(3)),
	link_type UInt16 COMMENT 'the link type of the packet, determining the meaning of the link slots' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the packet' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	truncated Bool COMMENT 'whether the packet is truncated',
	capture_length UInt32 COMMENT 'the captured length of the packet in bytes' CODEC(ZSTD(3)),
	layer_stack String COMMENT 'the network layer stack of the packet' CODEC(ZSTD(3)),
	link_1 String COMMENT 'link slot 1; meaning determined by link_type' CODEC(ZSTD(3)),
	link_2 String COMMENT 'link slot 2; meaning determined by link_type' CODEC(ZSTD(3)),
	link_3 String COMMENT 'link slot 3; meaning determined by link_type' CODEC(ZSTD(3)),
	link_4 String COMMENT 'link slot 4; meaning determined by link_type' CODEC(ZSTD(3)),
	link_5 String COMMENT 'link slot 5; meaning determined by link_type' CODEC(ZSTD(3)),
	link_6 String COMMENT 'link slot 6; meaning determined by link_type' CODEC(ZSTD(3)),
	link_7 String COMMENT 'link slot 7; meaning determined by link_type' CODEC(ZSTD(3)),
	link_8 String COMMENT 'link slot 8; meaning determined by link_type' CODEC(ZSTD(3)),
	link_9 String COMMENT 'link slot 9; meaning determined by link_type' CODEC(ZSTD(3)),
	link_10 String COMMENT 'link slot 10; meaning determined by link_type' CODEC(ZSTD(3)),
	link_11 String COMMENT 'link slot 11; meaning determined by link_type' CODEC(ZSTD(3)),
	link_12 String COMMENT 'link slot 12; meaning determined by link_type' CODEC(ZSTD(3)),
	link_13 String COMMENT 'link slot 13; meaning determined by link_type' CODEC(ZSTD(3)),
	link_14 String COMMENT 'link slot 14; meaning determined by link_type' CODEC(ZSTD(3)),
	link_15 String COMMENT 'link slot 15; meaning determined by link_type' CODEC(ZSTD(3)),
	link_16 String COMMENT 'link slot 16; meaning determined by link_type' CODEC(ZSTD(3)),
	payload String COMMENT 'the payload of the packet' CODEC(ZSTD(3)),
	ipv6_version UInt8 COMMENT 'the version of the IPv6 protocol, always 6' CODEC(ZSTD(3)),
	ipv6_traffic_class UInt8 COMMENT 'the traffic class of the IPv6 header for QoS' CODEC(ZSTD(3)),
	ipv6_flow_label UInt32 COMMENT 'the flow label of the IPv6 header identifying packets of the same flow' CODEC(ZSTD(3)),
	ipv6_length UInt16 COMMENT 'the payload length of the IPv6 packet excluding the base header' CODEC(ZSTD(3)),
	ipv6_next_header UInt8 COMMENT 'the next header type following the IPv6 base header' CODEC(ZSTD(3)),
	ipv6_hop_limit UInt8 COMMENT 'the hop limit of the IPv6 packet' CODEC(ZSTD(3)),
	ipv6_src IPv6 COMMENT 'the source IPv6 address',
	ipv6_dst IPv6 COMMENT 'the destination IPv6 address',
	ipv6_hop_by_hop String COMMENT 'the hop-by-hop options extension header of the IPv6 packet' CODEC(ZSTD(3)),
	ipv6_last_header UInt8 COMMENT 'the last header type of the IPv6 packet, usually the transport layer protocol' CODEC(ZSTD(3)),
	udp_stream_id FixedString(16) COMMENT 'the stream id of the UDP flow' CODEC(ZSTD(3)),
	udp_src_port UInt16 COMMENT 'the source port of the UDP header' CODEC(ZSTD(3)),
	udp_dst_port UInt16 COMMENT 'the destination port of the UDP header' CODEC(ZSTD(3)),
	udp_length UInt16 COMMENT 'the total length of the UDP datagram including the header and data' CODEC(ZSTD(3)),
	udp_checksum UInt16 COMMENT 'the checksum of the UDP header' CODEC(ZSTD(3)),
	INDEX idx_packet_ipv6_udps_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_packet_ipv6_udps_link_1 link_1 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_udps_link_2 link_2 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_udps_link_3 link_3 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_udps_link_4 link_4 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_udps_link_5 link_5 TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_packet_ipv6_udps_link_6 link_6 TYPE bloom_filter(0.02) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	timestamp,
	tenant,
	link_type,
	udp_stream_id,
	ipv6_flow_label,
	ipv6_last_header
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS network_stacks (
	id UUID COMMENT 'the globally unique id of the frame' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the frame belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the frame' CODEC(ZSTD(3)),
	trace_id UUID COMMENT 'the trace id linking the frame to its related records' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the frame' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	cli_2_srv Bool COMMENT 'whether the frame is in the client to server direction',
	top_proto UInt64 COMMENT 'the top layer protocol of the packet' CODEC(ZSTD(3)),
	proto UInt64 COMMENT 'the protocol of the current layer' CODEC(ZSTD(3)),
	seq UInt32 COMMENT 'the sequence of the frame keeping its order in the layer stack' CODEC(ZSTD(3)),
	payload_start_offset UInt64 COMMENT 'the payload start byte offset of the packet in its direction stream' CODEC(ZSTD(3)),
	payload_end_offset UInt64 COMMENT 'the payload end byte offset (exclusive) of the packet in its direction stream' CODEC(ZSTD(3)),
	level UInt8 COMMENT 'the protocol level of the layer (link, network, transport, application)' CODEC(ZSTD(3)),
	headers String COMMENT 'the JSON serialized header info of the layer' CODEC(ZSTD(3)),
	INDEX idx_network_stacks_id id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	tenant,
	capture,
	version,
	session_id,
	top_proto,
	proto,
	level,
	seq,
	timestamp
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 180 DAY DELETE;

CREATE TABLE IF NOT EXISTS http_transports (
	id UUID COMMENT 'the globally unique id of the HTTP transport' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the HTTP transport belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the HTTP transport' CODEC(ZSTD(3)),
	trace_id UUID COMMENT 'the trace id linking the HTTP transport to its related records' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the HTTP transport' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	client_ip IPv6 COMMENT 'the IP address of the HTTP client',
	client_port UInt16 COMMENT 'the source port of the HTTP client' CODEC(ZSTD(3)),
	client_isn UInt32 COMMENT 'the initial sequence number of the client TCP connection' CODEC(ZSTD(3)),
	server_ip IPv6 COMMENT 'the IP address of the HTTP server',
	server_port UInt16 COMMENT 'the destination port of the HTTP server' CODEC(ZSTD(3)),
	server_isn UInt32 COMMENT 'the initial sequence number of the server TCP connection' CODEC(ZSTD(3)),
	stream_index UInt32 COMMENT 'the index of the stream the HTTP request or response belongs to' CODEC(ZSTD(3)),
	tcp_stream_id FixedString(16) COMMENT 'the stream id of the TCP connection, shared with the packet tables' CODEC(ZSTD(3)),
	ip_version UInt8 COMMENT 'the IP protocol version of the transport' CODEC(ZSTD(3)),
	http_version LowCardinality(String) COMMENT 'the HTTP protocol version of the transport' CODEC(ZSTD(3)),
	rsp_status_code UInt16 COMMENT 'the status code of the HTTP response, 0 when no response is captured' CODEC(ZSTD(3)),
	rsp_status_text LowCardinality(String) COMMENT 'the reason phrase of the HTTP response status line' CODEC(ZSTD(3)),
	rsp_http_version LowCardinality(String) COMMENT 'the HTTP protocol version of the response' CODEC(ZSTD(3)),
	url String COMMENT 'the full URL of the HTTP request' CODEC(ZSTD(3)),
	scheme LowCardinality(String) COMMENT 'the scheme of the request URL' CODEC(ZSTD(3)),
	host String COMMENT 'the host of the request URL' CODEC(ZSTD(3)),
	path String COMMENT 'the path of the request URL' CODEC(ZSTD(3)),
	file_ext LowCardinality(String) COMMENT 'the file extension of the request path without the dot, lowercased' CODEC(ZSTD(3)),
	queries String COMMENT 'the query parameters of the request URL in JSON format' CODEC(ZSTD(3)),
	fragment String COMMENT 'the fragment of the request URL' CODEC(ZSTD(3)),
	method LowCardinality(String) COMMENT 'the HTTP request method' CODEC(ZSTD(3)),
	req_body String COMMENT 'the S3 object key of the request body' CODEC(ZSTD(3)),
	req_body_hash String COMMENT 'the HMAC-SHA256 digest (hex) of the request body' CODEC(ZSTD(3)),
	req_body_length Int64 COMMENT 'the byte length of the request body' CODEC(ZSTD(3)),
	req_hdr_authorization String COMMENT 'the Authorization header containing the credentials for authenticating to the server' CODEC(ZSTD(3)),
	req_hdr_proxy_authorization String COMMENT 'the Proxy-Authorization header containing the credentials for authenticating to the proxy' CODEC(ZSTD(3)),
	req_hdr_cache_control LowCardinality(String) COMMENT 'the Cache-Control header specifying the directives all caching mechanisms must obey' CODEC(ZSTD(3)),
	req_hdr_if_match String COMMENT 'the If-Match header performing the request only if the resource matches one of the given ETags' CODEC(ZSTD(3)),
	req_hdr_if_none_match String COMMENT 'the If-None-Match header performing the request only if the resource matches none of the given ETags' CODEC(ZSTD(3)),
	req_hdr_if_modified_since String COMMENT 'the If-Modified-Since header transferring the resource only if it was modified after the given date' CODEC(ZSTD(3)),
	req_hdr_if_unmodified_since String COMMENT 'the If-Unmodified-Since header transferring the resource only if it was not modified after the given date' CODEC(ZSTD(3)),
	req_hdr_if_range String COMMENT 'the If-Range header requesting the given range only when the ETag or date matches the remote resource' CODEC(ZSTD(3)),
	req_hdr_connection LowCardinality(String) COMMENT 'the Connection header controlling whether the network connection stays open after the current transaction' CODEC(ZSTD(3)),
	req_hdr_keep_alive String COMMENT 'the Keep-Alive header controlling how long the persistent connection stays open and the maximum number of requests' CODEC(ZSTD(3)),
	req_hdr_accept LowCardinality(String) COMMENT 'the Accept header listing the acceptable MIME types of the response' CODEC(ZSTD(3)),
	req_hdr_accept_encoding LowCardinality(String) COMMENT 'the Accept-Encoding header listing the acceptable content encodings, usually compression algorithms' CODEC(ZSTD(3)),
	req_hdr_accept_language LowCardinality(String) COMMENT 'the Accept-Language header listing the acceptable natural languages, only a hint' CODEC(ZSTD(3)),
	req_hdr_expect LowCardinality(String) COMMENT 'the Expect header indicating the expectations the server must meet to process the request, e.g. 100-continue' CODEC(ZSTD(3)),
	req_hdr_max_forwards Int32 COMMENT 'the Max-Forwards header limiting the maximum number of proxies the request can pass through' CODEC(ZSTD(3)),
	req_hdr_cookie String COMMENT 'the Cookie header containing the cookies sent by the client' CODEC(ZSTD(3)),
	req_hdr_origin String COMMENT 'the Origin header indicating the origin (scheme + host + port) the request is made from' CODEC(ZSTD(3)),
	req_hdr_access_control_request_headers String COMMENT 'the Access-Control-Request-Headers header of the CORS preflight telling the server which headers the actual request will use' CODEC(ZSTD(3)),
	req_hdr_access_control_request_method LowCardinality(String) COMMENT 'the Access-Control-Request-Method header of the CORS preflight telling the server which HTTP method the actual request will use' CODEC(ZSTD(3)),
	req_hdr_content_type LowCardinality(String) COMMENT 'the Content-Type header identifying the media format of the request body' CODEC(ZSTD(3)),
	req_hdr_content_length Int64 COMMENT 'the Content-Length header indicating the size of the request body in decimal bytes' CODEC(ZSTD(3)),
	req_hdr_content_encoding LowCardinality(String) COMMENT 'the Content-Encoding header specifying the compression algorithm of the request body' CODEC(ZSTD(3)),
	req_hdr_content_language LowCardinality(String) COMMENT 'the Content-Language header describing the human language of the request body' CODEC(ZSTD(3)),
	req_hdr_forwarded String COMMENT 'the Forwarded header containing the information of the proxy chain on the client-facing side' CODEC(ZSTD(3)),
	req_hdr_via String COMMENT 'the Via header added by proxies recording the intermediate nodes the request passed through' CODEC(ZSTD(3)),
	req_hdr_range String COMMENT 'the Range header telling the server which part of the document to return, for resumable download' CODEC(ZSTD(3)),
	req_hdr_from String COMMENT 'the From header containing the email address of the human controlling the user agent' CODEC(ZSTD(3)),
	req_hdr_host String COMMENT 'the Host header specifying the domain and optional TCP port of the target server' CODEC(ZSTD(3)),
	req_hdr_referer String COMMENT 'the Referer header containing the address of the previous web page linking to the current request' CODEC(ZSTD(3)),
	req_hdr_referrer_policy LowCardinality(String) COMMENT 'the Referrer-Policy header specifying which referrer information is sent in the request' CODEC(ZSTD(3)),
	req_hdr_user_agent String COMMENT 'the User-Agent header identifying the application, OS, vendor or version of the requester' CODEC(ZSTD(3)),
	req_hdr_te LowCardinality(String) COMMENT 'the TE header specifying the transfer encodings the user agent is willing to accept' CODEC(ZSTD(3)),
	req_hdr_transfer_encoding LowCardinality(String) COMMENT 'the Transfer-Encoding header specifying the encoding form used to transfer the resource, e.g. chunked' CODEC(ZSTD(3)),
	req_hdr_trailer String COMMENT 'the Trailer header allowing the sender to include extra metadata fields at the end of a chunked message' CODEC(ZSTD(3)),
	req_hdr_sec_websocket_key String COMMENT 'the Sec-WebSocket-Key header of the WebSocket handshake containing a key to verify the client intends to open the connection' CODEC(ZSTD(3)),
	req_hdr_sec_websocket_version String COMMENT 'the Sec-WebSocket-Version header indicating the WebSocket protocol version of the client' CODEC(ZSTD(3)),
	req_hdr_sec_websocket_protocol String COMMENT 'the Sec-WebSocket-Protocol header listing the subprotocols the client supports in order of preference' CODEC(ZSTD(3)),
	req_hdr_sec_websocket_extensions String COMMENT 'the Sec-WebSocket-Extensions header listing the WebSocket extensions the client supports in order of preference' CODEC(ZSTD(3)),
	req_hdr_sec_fetch_site LowCardinality(String) COMMENT 'the Sec-Fetch-Site header indicating the relationship between the request initiator and the target origin' CODEC(ZSTD(3)),
	req_hdr_sec_fetch_mode LowCardinality(String) COMMENT 'the Sec-Fetch-Mode header indicating the mode of the request' CODEC(ZSTD(3)),
	req_hdr_sec_fetch_user LowCardinality(String) COMMENT 'the Sec-Fetch-User header indicating whether the navigation request is triggered by user activation' CODEC(ZSTD(3)),
	req_hdr_sec_fetch_dest LowCardinality(String) COMMENT 'the Sec-Fetch-Dest header indicating the destination type of the request' CODEC(ZSTD(3)),
	req_hdr_sec_purpose LowCardinality(String) COMMENT 'the Sec-Purpose header indicating the purpose of the request, e.g. prefetch' CODEC(ZSTD(3)),
	req_hdr_service_worker_navigation_preload String COMMENT 'the Service-Worker-Navigation-Preload header sent in the preload request issued during the service worker startup' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua String COMMENT 'the Sec-CH-UA header containing the brand and version information of the user agent' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_arch LowCardinality(String) COMMENT 'the Sec-CH-UA-Arch header indicating the CPU architecture of the user agent platform' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_bitness LowCardinality(String) COMMENT 'the Sec-CH-UA-Bitness header indicating the CPU architecture bitness of the user agent platform' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_full_version String COMMENT 'the Sec-CH-UA-Full-Version header containing the full semantic version string of the user agent' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_full_version_list String COMMENT 'the Sec-CH-UA-Full-Version-List header containing the full versions of each brand in the user agent brand list' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_mobile LowCardinality(String) COMMENT 'the Sec-CH-UA-Mobile header indicating whether the user agent runs on a mobile device' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_model String COMMENT 'the Sec-CH-UA-Model header indicating the device model of the user agent' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_platform LowCardinality(String) COMMENT 'the Sec-CH-UA-Platform header indicating the underlying platform of the user agent' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_platform_version String COMMENT 'the Sec-CH-UA-Platform-Version header indicating the version of the user agent platform' CODEC(ZSTD(3)),
	req_hdr_sec_ch_ua_wow64 LowCardinality(String) COMMENT 'the Sec-CH-UA-WoW64 header indicating whether the user agent binary runs in 32-bit mode on 64-bit Windows' CODEC(ZSTD(3)),
	req_hdr_sec_ch_prefers_color_scheme LowCardinality(String) COMMENT 'the Sec-CH-Prefers-Color-Scheme header indicating the user preference for dark or light color scheme' CODEC(ZSTD(3)),
	req_hdr_sec_ch_prefers_reduced_motion LowCardinality(String) COMMENT 'the Sec-CH-Prefers-Reduced-Motion header indicating the user preference for reduced animation and layout changes' CODEC(ZSTD(3)),
	req_hdr_sec_ch_prefers_reduced_transparency LowCardinality(String) COMMENT 'the Sec-CH-Prefers-Reduced-Transparency header indicating the user preference for reduced transparency' CODEC(ZSTD(3)),
	req_hdr_want_content_digest String COMMENT 'the Want-Content-Digest header expressing the wish to receive the content digest via the Content-Digest header' CODEC(ZSTD(3)),
	req_hdr_want_repr_digest String COMMENT 'the Want-Repr-Digest header expressing the wish to receive the representation digest via the Repr-Digest header' CODEC(ZSTD(3)),
	req_hdr_upgrade_insecure_requests LowCardinality(String) COMMENT 'the Upgrade-Insecure-Requests header signaling the preference for encrypted and authenticated responses' CODEC(ZSTD(3)),
	req_hdr_date String COMMENT 'the Date header containing the date and time the message was created' CODEC(ZSTD(3)),
	req_hdr_link String COMMENT 'the Link header providing a way to serialize one or more links, semantically equivalent to the HTML link element' CODEC(ZSTD(3)),
	req_hdr_upgrade String COMMENT 'the Upgrade header used to upgrade an established connection to a different protocol' CODEC(ZSTD(3)),
	req_hdr_priority String COMMENT 'the Priority header hinting the priority of the resource request on the connection' CODEC(ZSTD(3)),
	req_hdr_alt_used String COMMENT 'the Alt-Used header identifying the alternative service in use' CODEC(ZSTD(3)),
	req_hdr_x_forwarded_for String COMMENT 'the X-Forwarded-For header carrying the client IP chain through proxies' CODEC(ZSTD(3)),
	req_hdr_x_real_ip String COMMENT 'the X-Real-IP header carrying the real client IP behind a gateway' CODEC(ZSTD(3)),
	req_hdr_x_forwarded_proto LowCardinality(String) COMMENT 'the X-Forwarded-Proto header carrying the original scheme seen by the proxy' CODEC(ZSTD(3)),
	req_hdr_x_forwarded_host String COMMENT 'the X-Forwarded-Host header carrying the original host seen by the proxy' CODEC(ZSTD(3)),
	req_hdr_x_forwarded_port String COMMENT 'the X-Forwarded-Port header carrying the original port seen by the proxy' CODEC(ZSTD(3)),
	req_hdr_x_request_id String COMMENT 'the X-Request-ID header carrying the unique request identifier' CODEC(ZSTD(3)),
	req_hdr_x_correlation_id String COMMENT 'the X-Correlation-ID header carrying the business correlation identifier' CODEC(ZSTD(3)),
	req_hdr_traceparent String COMMENT 'the W3C Trace Context traceparent header' CODEC(ZSTD(3)),
	req_hdr_tracestate String COMMENT 'the W3C Trace Context tracestate header' CODEC(ZSTD(3)),
	req_hdr_baggage String COMMENT 'the W3C Baggage header carrying cross-service business context' CODEC(ZSTD(3)),
	req_hdr_content_digest String COMMENT 'the Content-Digest header carrying the digest of the request content' CODEC(ZSTD(3)),
	req_hdr_repr_digest String COMMENT 'the Repr-Digest header carrying the digest of the request representation' CODEC(ZSTD(3)),
	req_hdr_digest String COMMENT 'the legacy Digest header of the request' CODEC(ZSTD(3)),
	rsp_body String COMMENT 'the S3 object key of the response body' CODEC(ZSTD(3)),
	rsp_body_hash String COMMENT 'the HMAC-SHA256 digest (hex) of the response body' CODEC(ZSTD(3)),
	rsp_body_length Int64 COMMENT 'the byte length of the response body' CODEC(ZSTD(3)),
	rsp_hdr_www_authenticate String COMMENT 'the WWW-Authenticate header defining the authentication method and parameters for accessing the resource' CODEC(ZSTD(3)),
	rsp_hdr_proxy_authenticate String COMMENT 'the Proxy-Authenticate header defining the authentication method for accessing the resource behind the proxy' CODEC(ZSTD(3)),
	rsp_hdr_age Int64 COMMENT 'the Age header indicating the time in seconds the object has been stored in the proxy cache' CODEC(ZSTD(3)),
	rsp_hdr_cache_control LowCardinality(String) COMMENT 'the Cache-Control header specifying the directives all caching mechanisms in the response chain must obey' CODEC(ZSTD(3)),
	rsp_hdr_clear_site_data String COMMENT 'the Clear-Site-Data header clearing the browser data associated with the requesting website' CODEC(ZSTD(3)),
	rsp_hdr_expires String COMMENT 'the Expires header containing the date/time after which the cached copy of the response is considered stale' CODEC(ZSTD(3)),
	rsp_hdr_no_vary_search String COMMENT 'the No-Vary-Search header defining a set of rules for how URL query parameters affect cache matching' CODEC(ZSTD(3)),
	rsp_hdr_last_modified String COMMENT 'the Last-Modified header containing the last modification date of the resource' CODEC(ZSTD(3)),
	rsp_hdr_etag String COMMENT 'the ETag header containing a unique string identifying the version of the resource' CODEC(ZSTD(3)),
	rsp_hdr_vary LowCardinality(String) COMMENT 'the Vary header determining how to match request headers to decide whether a cached response can be used' CODEC(ZSTD(3)),
	rsp_hdr_connection LowCardinality(String) COMMENT 'the Connection header controlling whether the network connection stays open after the current transaction' CODEC(ZSTD(3)),
	rsp_hdr_keep_alive String COMMENT 'the Keep-Alive header setting the timeout and the maximum number of requests of the persistent connection' CODEC(ZSTD(3)),
	rsp_hdr_accept_patch String COMMENT 'the Accept-Patch header advertising the media types the server can understand in a PATCH response' CODEC(ZSTD(3)),
	rsp_hdr_accept_post String COMMENT 'the Accept-Post header advertising the media types the server can understand in a POST response' CODEC(ZSTD(3)),
	rsp_hdr_set_cookie String COMMENT 'the Set-Cookie header sending a cookie from the server to the user agent' CODEC(ZSTD(3)),
	rsp_hdr_access_control_allow_credentials LowCardinality(String) COMMENT 'the Access-Control-Allow-Credentials header indicating whether the response can be exposed when the credentials flag is true' CODEC(ZSTD(3)),
	rsp_hdr_access_control_allow_headers String COMMENT 'the Access-Control-Allow-Headers header indicating which HTTP headers can be used in the actual request' CODEC(ZSTD(3)),
	rsp_hdr_access_control_allow_methods String COMMENT 'the Access-Control-Allow-Methods header specifying the HTTP methods allowed to access the resource' CODEC(ZSTD(3)),
	rsp_hdr_access_control_allow_origin String COMMENT 'the Access-Control-Allow-Origin header indicating whether the response can be shared, with the value * or a specific origin' CODEC(ZSTD(3)),
	rsp_hdr_access_control_expose_headers String COMMENT 'the Access-Control-Expose-Headers header listing the headers that can be exposed to scripts as part of the response' CODEC(ZSTD(3)),
	rsp_hdr_access_control_max_age Int64 COMMENT 'the Access-Control-Max-Age header indicating how long in seconds the preflight result can be cached' CODEC(ZSTD(3)),
	rsp_hdr_timing_allow_origin String COMMENT 'the Timing-Allow-Origin header specifying the origins allowed to access the Resource Timing API attribute values' CODEC(ZSTD(3)),
	rsp_hdr_content_disposition String COMMENT 'the Content-Disposition header indicating whether the transferred resource should be displayed inline or handled as a download' CODEC(ZSTD(3)),
	rsp_hdr_content_digest String COMMENT 'the Content-Digest header providing the digest of the byte stream of the HTTP message' CODEC(ZSTD(3)),
	rsp_hdr_repr_digest String COMMENT 'the Repr-Digest header providing the digest of the representation of the target resource before transfer' CODEC(ZSTD(3)),
	rsp_hdr_content_type LowCardinality(String) COMMENT 'the Content-Type header identifying the media format of the response body' CODEC(ZSTD(3)),
	rsp_hdr_content_length Int64 COMMENT 'the Content-Length header indicating the size of the response body in decimal bytes' CODEC(ZSTD(3)),
	rsp_hdr_content_encoding LowCardinality(String) COMMENT 'the Content-Encoding header specifying the compression algorithm of the response body' CODEC(ZSTD(3)),
	rsp_hdr_content_language LowCardinality(String) COMMENT 'the Content-Language header describing the human language of the response body' CODEC(ZSTD(3)),
	rsp_hdr_content_location String COMMENT 'the Content-Location header indicating the alternate location of the returned data' CODEC(ZSTD(3)),
	rsp_hdr_forwarded String COMMENT 'the Forwarded header containing the information of the proxy chain on the client-facing side' CODEC(ZSTD(3)),
	rsp_hdr_via String COMMENT 'the Via header added by proxies recording the intermediate nodes the response passed through' CODEC(ZSTD(3)),
	rsp_hdr_accept_ranges LowCardinality(String) COMMENT 'the Accept-Ranges header indicating whether the server supports range requests and the used unit' CODEC(ZSTD(3)),
	rsp_hdr_content_range String COMMENT 'the Content-Range header indicating the position of the partial message in the full body' CODEC(ZSTD(3)),
	rsp_hdr_location String COMMENT 'the Location header indicating the target URL the page should be redirected to' CODEC(ZSTD(3)),
	rsp_hdr_refresh String COMMENT 'the Refresh header instructing the browser to reload the page or redirect to another page' CODEC(ZSTD(3)),
	rsp_hdr_allow String COMMENT 'the Allow header listing the HTTP methods supported by the target resource' CODEC(ZSTD(3)),
	rsp_hdr_server LowCardinality(String) COMMENT 'the Server header containing the software information of the origin server handling the request' CODEC(ZSTD(3)),
	rsp_hdr_cross_origin_embedder_policy LowCardinality(String) COMMENT 'the Cross-Origin-Embedder-Policy (COEP) header declaring the embedder policy for the given document' CODEC(ZSTD(3)),
	rsp_hdr_cross_origin_opener_policy LowCardinality(String) COMMENT 'the Cross-Origin-Opener-Policy (COOP) header preventing other origins from opening or controlling the window' CODEC(ZSTD(3)),
	rsp_hdr_cross_origin_resource_policy LowCardinality(String) COMMENT 'the Cross-Origin-Resource-Policy (CORP) header preventing other origins from reading the response of the resource' CODEC(ZSTD(3)),
	rsp_hdr_content_security_policy String COMMENT 'the Content-Security-Policy (CSP) header controlling which resources the user agent can load for the given page' CODEC(ZSTD(3)),
	rsp_hdr_content_security_policy_report_only String COMMENT 'the Content-Security-Policy-Report-Only header allowing to experiment with the policy effects by monitoring without enforcement' CODEC(ZSTD(3)),
	rsp_hdr_expect_ct String COMMENT 'the Expect-CT header allowing websites to report and enforce certificate transparency requirements' CODEC(ZSTD(3)),
	rsp_hdr_permissions_policy String COMMENT 'the Permissions-Policy header allowing and denying the use of browser features in the site and its embedded iframes' CODEC(ZSTD(3)),
	rsp_hdr_strict_transport_security String COMMENT 'the Strict-Transport-Security (HSTS) header forcing communication over HTTPS instead of HTTP' CODEC(ZSTD(3)),
	rsp_hdr_x_content_type_options LowCardinality(String) COMMENT 'the X-Content-Type-Options header disabling MIME sniffing and forcing the browser to use the declared Content-Type' CODEC(ZSTD(3)),
	rsp_hdr_x_frame_options LowCardinality(String) COMMENT 'the X-Frame-Options (XFO) header indicating whether the page can be rendered in a frame, iframe, embed or object' CODEC(ZSTD(3)),
	rsp_hdr_x_permitted_cross_domain_policies LowCardinality(String) COMMENT 'the X-Permitted-Cross-Domain-Policies header overriding the cross-domain policy file to prevent unwanted requests' CODEC(ZSTD(3)),
	rsp_hdr_x_powered_by LowCardinality(String) COMMENT 'the X-Powered-By header set by the hosting environment or framework containing information about the tech stack' CODEC(ZSTD(3)),
	rsp_hdr_x_xss_protection LowCardinality(String) COMMENT 'the X-XSS-Protection header enabling the cross-site scripting filter of the browser' CODEC(ZSTD(3)),
	rsp_hdr_reporting_endpoints String COMMENT 'the Reporting-Endpoints header specifying the server endpoints for the browser to send warning and error reports' CODEC(ZSTD(3)),
	rsp_hdr_report_to String COMMENT 'the Report-To header specifying the server endpoints for the browser to send reports (legacy)' CODEC(ZSTD(3)),
	rsp_hdr_transfer_encoding LowCardinality(String) COMMENT 'the Transfer-Encoding header specifying the encoding form used to transfer the resource, e.g. chunked' CODEC(ZSTD(3)),
	rsp_hdr_trailer String COMMENT 'the Trailer header allowing the sender to include extra metadata fields at the end of a chunked message' CODEC(ZSTD(3)),
	rsp_hdr_sec_websocket_accept String COMMENT 'the Sec-WebSocket-Accept header of the WebSocket handshake indicating the server is willing to upgrade the connection' CODEC(ZSTD(3)),
	rsp_hdr_sec_websocket_protocol String COMMENT 'the Sec-WebSocket-Protocol header indicating the subprotocol chosen by the server from the client preferences' CODEC(ZSTD(3)),
	rsp_hdr_sec_websocket_extensions String COMMENT 'the Sec-WebSocket-Extensions header indicating the extension chosen by the server from the client preferences' CODEC(ZSTD(3)),
	rsp_hdr_accept_ch String COMMENT 'the Accept-CH header advertising which client hint headers the server supports' CODEC(ZSTD(3)),
	rsp_hdr_critical_ch String COMMENT 'the Critical-CH header specifying which of the accepted client hints are critical' CODEC(ZSTD(3)),
	rsp_hdr_attribution_reporting_eligible String COMMENT 'the Attribution-Reporting-Eligible header indicating that the response is eligible to register an attribution source or trigger' CODEC(ZSTD(3)),
	rsp_hdr_attribution_reporting_register_source String COMMENT 'the Attribution-Reporting-Register-Source header used to register an attribution source' CODEC(ZSTD(3)),
	rsp_hdr_attribution_reporting_register_trigger String COMMENT 'the Attribution-Reporting-Register-Trigger header used to register an attribution trigger' CODEC(ZSTD(3)),
	rsp_hdr_date String COMMENT 'the Date header containing the date and time the message was created' CODEC(ZSTD(3)),
	rsp_hdr_link String COMMENT 'the Link header providing a way to serialize links, semantically equivalent to the HTML link element' CODEC(ZSTD(3)),
	rsp_hdr_retry_after String COMMENT 'the Retry-After header indicating the time the user agent should wait before making the next request' CODEC(ZSTD(3)),
	rsp_hdr_server_timing String COMMENT 'the Server-Timing header conveying one or more performance parameters or descriptions of the request-response cycle' CODEC(ZSTD(3)),
	rsp_hdr_service_worker String COMMENT 'the Service-Worker header included in the fetch requests of service worker script resources' CODEC(ZSTD(3)),
	rsp_hdr_service_worker_allowed String COMMENT 'the Service-Worker-Allowed header removing the path restriction of the service worker registration' CODEC(ZSTD(3)),
	rsp_hdr_source_map String COMMENT 'the SourceMap header linking to the source map file so debuggers can step through the original source code' CODEC(ZSTD(3)),
	rsp_hdr_upgrade String COMMENT 'the Upgrade header used to upgrade an established connection to a different protocol' CODEC(ZSTD(3)),
	rsp_hdr_alt_svc String COMMENT 'the Alt-Svc header listing the alternative ways to access the service' CODEC(ZSTD(3)),
	rsp_hdr_priority String COMMENT 'the Priority header used by the server to readjust the priority of the request' CODEC(ZSTD(3)),
	rsp_hdr_x_request_id String COMMENT 'the X-Request-ID header echoing the unique request identifier' CODEC(ZSTD(3)),
	rsp_hdr_x_correlation_id String COMMENT 'the X-Correlation-ID header carrying the business correlation identifier' CODEC(ZSTD(3)),
	rsp_hdr_traceparent String COMMENT 'the W3C Trace Context traceparent header of the response' CODEC(ZSTD(3)),
	rsp_hdr_tracestate String COMMENT 'the W3C Trace Context tracestate header of the response' CODEC(ZSTD(3)),
	rsp_hdr_x_cache LowCardinality(String) COMMENT 'the X-Cache header reporting the CDN or proxy cache status, e.g. HIT, MISS' CODEC(ZSTD(3)),
	rsp_hdr_cf_ray String COMMENT 'the CF-Ray header identifying the Cloudflare request' CODEC(ZSTD(3)),
	rsp_hdr_x_run_time String COMMENT 'the X-Runtime header reporting the request processing time injected by the framework' CODEC(ZSTD(3)),
	rsp_hdr_content_md5 String COMMENT 'the Content-MD5 header carrying the Base64 MD5 digest of the response body' CODEC(ZSTD(3)),
	req_extra_headers String COMMENT 'the encrypted request headers not covered by the wide table columns, plaintext is a JSON object mapping header name to all values' CODEC(ZSTD(3)),
	rsp_extra_headers String COMMENT 'the encrypted response headers not covered by the wide table columns, plaintext is a JSON object mapping header name to all values' CODEC(ZSTD(3)),
	client_consumed UInt64 COMMENT 'the bytes consumed by the client side' CODEC(ZSTD(3)),
	client_start_payload_offset UInt64 COMMENT 'the start payload offset consumed by the client' CODEC(ZSTD(3)),
	client_end_payload_offset UInt64 COMMENT 'the end payload offset consumed by the client' CODEC(ZSTD(3)),
	client_start_timestamp DateTime64(6, 'UTC') COMMENT 'the start timestamp of the client side payload' CODEC(ZSTD(3)),
	client_end_timestamp DateTime64(6, 'UTC') COMMENT 'the end timestamp of the client side payload' CODEC(ZSTD(3)),
	server_consumed UInt64 COMMENT 'the bytes consumed by the server side' CODEC(ZSTD(3)),
	server_start_payload_offset UInt64 COMMENT 'the start payload offset consumed by the server' CODEC(ZSTD(3)),
	server_end_payload_offset UInt64 COMMENT 'the end payload offset consumed by the server' CODEC(ZSTD(3)),
	server_start_timestamp DateTime64(6, 'UTC') COMMENT 'the start timestamp of the server side payload' CODEC(ZSTD(3)),
	server_end_timestamp DateTime64(6, 'UTC') COMMENT 'the end timestamp of the server side payload' CODEC(ZSTD(3)),
	request_timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the first request byte' CODEC(DoubleDelta, ZSTD(3)),
	req_duration_ms Float64 COMMENT 'the milliseconds spent sending the request' CODEC(ZSTD(3)),
	rsp_duration_ms Float64 COMMENT 'the milliseconds spent sending the response' CODEC(ZSTD(3)),
	ttfb_ms Float64 COMMENT 'the time to first byte in milliseconds' CODEC(ZSTD(3)),
	duration_ms Float64 COMMENT 'the total transaction duration in milliseconds' CODEC(ZSTD(3)),
	timing_valid Bool COMMENT 'whether the timing fields are reliable; false means the four duration values are placeholders',
	fp_tcp_client_os String COMMENT 'the passive fingerprint guessed OS of the TCP client' CODEC(ZSTD(3)),
	fp_tcp_client_os_quality Float64 COMMENT 'the match quality of the client OS fingerprint' CODEC(ZSTD(3)),
	fp_tcp_client_sig String COMMENT 'the passive fingerprint signature of the TCP client' CODEC(ZSTD(3)),
	fp_tcp_server_os String COMMENT 'the passive fingerprint guessed OS of the TCP server' CODEC(ZSTD(3)),
	fp_tcp_server_os_quality Float64 COMMENT 'the match quality of the server OS fingerprint' CODEC(ZSTD(3)),
	fp_tcp_server_sig String COMMENT 'the passive fingerprint signature of the TCP server' CODEC(ZSTD(3)),
	fp_tcp_mtu UInt16 COMMENT 'the MTU derived from the TCP passive fingerprint' CODEC(ZSTD(3)),
	fp_tcp_handshake_captured Bool COMMENT 'whether a handshake sample (SYN or SYN-ACK) is captured for the flow' CODEC(ZSTD(3)),
	fp_http_browser String COMMENT 'the guessed browser from the HTTP fingerprint' CODEC(ZSTD(3)),
	fp_http_browser_quality Float64 COMMENT 'the match quality of the guessed browser' CODEC(ZSTD(3)),
	fp_http_server String COMMENT 'the guessed server from the HTTP fingerprint' CODEC(ZSTD(3)),
	fp_http_server_quality Float64 COMMENT 'the match quality of the guessed server' CODEC(ZSTD(3)),
	fp_http_language String COMMENT 'the guessed language from the HTTP fingerprint' CODEC(ZSTD(3)),
	fp_device_guess String COMMENT 'the guessed device category from the HTTP fingerprint' CODEC(ZSTD(3)),
	api_id FixedString(16) COMMENT 'the id of the API method node the transport is recognized as, empty when not recognized' CODEC(ZSTD(3)),
	api String COMMENT 'the API path template (with endpoint) the transport is recognized as, empty when not recognized' CODEC(ZSTD(3)),
	api_confidence Float64 COMMENT 'the recognition confidence between 0 and 1, 0 when not recognized' CODEC(ZSTD(3)),
	api_batch UInt32 COMMENT 'the API tree batch used by the recognition, for correlation with http_api_nodes and http_api_meta' CODEC(ZSTD(3)),
	client_id String COMMENT 'the client identity extracted by the tenant identity rules, anonymous when not identified' CODEC(ZSTD(3)),
	user_id String COMMENT 'the user identity extracted by the tenant identity rules, anonymous when not identified' CODEC(ZSTD(3)),
	tags Array(String) COMMENT 'the deduplicated and sorted risk tags of the transport',
	tag_rules String COMMENT 'the tag rule provenance of the transport: tag -> rule ids, stored as a JSON text' CODEC(ZSTD(3)),
	CONSTRAINT ck_http_transports_http_version_not_empty CHECK http_version != '',
	CONSTRAINT ck_http_transports_rsp_http_version_not_empty CHECK rsp_http_version != '',
	CONSTRAINT ck_http_transports_method_not_empty CHECK method != '',
	CONSTRAINT ck_http_transports_client_id_not_empty CHECK client_id != '',
	CONSTRAINT ck_http_transports_user_id_not_empty CHECK user_id != '',
	INDEX idx_http_transports_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_http_transports_client_ip client_ip TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http_transports_server_ip server_ip TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http_transports_client_port client_port TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http_transports_server_port server_port TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http_transports_method method TYPE set(32) GRANULARITY 1,
	INDEX idx_http_transports_host host TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http_transports_path path TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_http_transports_http_version http_version TYPE set(16) GRANULARITY 1,
	INDEX idx_http_transports_file_ext file_ext TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http_transports_rsp_status_code rsp_status_code TYPE set(64) GRANULARITY 1,
	INDEX idx_http_transports_tcp_stream_id tcp_stream_id TYPE bloom_filter(0.01) GRANULARITY 4
) ENGINE = MergeTree()
ORDER BY (
	timestamp,
	tenant,
	client_port,
	server_port,
	ip_version,
	client_ip,
	server_ip
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 180 DAY DELETE;

CREATE TABLE IF NOT EXISTS http2_transports (
	id UUID COMMENT 'the globally unique id of the HTTP/2 stream' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the HTTP/2 stream belongs to' CODEC(ZSTD(3)),
	capture LowCardinality(String) COMMENT 'the name of the capturer' CODEC(ZSTD(3)),
	version LowCardinality(String) COMMENT 'the version of the capturer' CODEC(ZSTD(3)),
	session_id UUID COMMENT 'the session id of the HTTP/2 stream' CODEC(ZSTD(3)),
	trace_id UUID COMMENT 'the trace id linking the HTTP/2 stream to its related records' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the HTTP/2 stream' CODEC(DoubleDelta, ZSTD(3)),
	created_at DateTime64(6, 'UTC') COMMENT 'the time the record is created' CODEC(DoubleDelta, ZSTD(3)),
	client_ip IPv6 COMMENT 'the IP address of the HTTP/2 client',
	client_port UInt16 COMMENT 'the source port of the HTTP/2 client' CODEC(ZSTD(3)),
	client_isn UInt32 COMMENT 'the initial sequence number of the client TCP connection' CODEC(ZSTD(3)),
	server_ip IPv6 COMMENT 'the IP address of the HTTP/2 server',
	server_port UInt16 COMMENT 'the destination port of the HTTP/2 server' CODEC(ZSTD(3)),
	server_isn UInt32 COMMENT 'the initial sequence number of the server TCP connection' CODEC(ZSTD(3)),
	ip_version UInt8 COMMENT 'the IP protocol version of the connection' CODEC(ZSTD(3)),
	tcp_stream_id FixedString(16) COMMENT 'the stream id of the TCP connection, shared with the packet tables' CODEC(ZSTD(3)),
	stream_id UInt32 COMMENT 'the HTTP/2 stream identifier' CODEC(ZSTD(3)),
	parent_stream_id UInt32 COMMENT 'the parent stream identifier of a server push stream, 0 for regular streams' CODEC(ZSTD(3)),
	is_push Bool COMMENT 'whether the stream is created by a PUSH_PROMISE frame',
	weight UInt8 COMMENT 'the stream weight recorded by the PRIORITY frame' CODEC(ZSTD(3)),
	exclusive Bool COMMENT 'whether the stream is exclusive as recorded by the PRIORITY frame',
	req_end_stream Bool COMMENT 'whether the request side ends with END_STREAM',
	rsp_end_stream Bool COMMENT 'whether the response side ends with END_STREAM',
	rst_error_code UInt32 COMMENT 'the error code carried by RST_STREAM, 0 when no RST_STREAM is captured' CODEC(ZSTD(3)),
	goaway_last_stream_id UInt32 COMMENT 'the last stream id carried by GOAWAY, 0 when no GOAWAY is captured' CODEC(ZSTD(3)),
	goaway_error_code UInt32 COMMENT 'the error code carried by GOAWAY, 0 when no GOAWAY is captured' CODEC(ZSTD(3)),
	method LowCardinality(String) COMMENT 'the request method taken from the :method pseudo header' CODEC(ZSTD(3)),
	scheme LowCardinality(String) COMMENT 'the request scheme taken from the :scheme pseudo header' CODEC(ZSTD(3)),
	authority String COMMENT 'the request authority taken from the :authority pseudo header, equivalent to the h1 Host' CODEC(ZSTD(3)),
	path String COMMENT 'the request path taken from the :path pseudo header without the query string' CODEC(ZSTD(3)),
	url String COMMENT 'the full URL rebuilt from scheme, authority, path and query' CODEC(ZSTD(3)),
	queries String COMMENT 'the query parameters of the request URL in JSON format' CODEC(ZSTD(3)),
	file_ext LowCardinality(String) COMMENT 'the file extension of the request path without the dot, lowercased' CODEC(ZSTD(3)),
	req_headers String COMMENT 'the encrypted request headers, plaintext is an ordered JSON array of [name, value] pairs keeping order and duplicates' CODEC(ZSTD(3)),
	req_trailers String COMMENT 'the encrypted request trailers, plaintext is an ordered JSON array of [name, value] pairs keeping order and duplicates' CODEC(ZSTD(3)),
	req_body String COMMENT 'the S3 object key of the request body' CODEC(ZSTD(3)),
	req_body_hash String COMMENT 'the HMAC-SHA256 digest (hex) of the request body' CODEC(ZSTD(3)),
	req_body_length Int64 COMMENT 'the real byte length of the request body' CODEC(ZSTD(3)),
	req_body_truncated Bool COMMENT 'whether the request body is truncated to the stream limit prefix',
	req_body_skipped Bool COMMENT 'whether the request body is not stored in S3 because of a missing S3 client',
	rsp_status_code UInt16 COMMENT 'the response status code taken from the :status pseudo header, 0 when no response is captured' CODEC(ZSTD(3)),
	rsp_headers String COMMENT 'the encrypted response headers, plaintext is an ordered JSON array of [name, value] pairs keeping order and duplicates' CODEC(ZSTD(3)),
	rsp_trailers String COMMENT 'the encrypted response trailers, plaintext is an ordered JSON array of [name, value] pairs keeping order and duplicates' CODEC(ZSTD(3)),
	rsp_body String COMMENT 'the S3 object key of the response body' CODEC(ZSTD(3)),
	rsp_body_hash String COMMENT 'the HMAC-SHA256 digest (hex) of the response body' CODEC(ZSTD(3)),
	rsp_body_length Int64 COMMENT 'the real byte length of the response body' CODEC(ZSTD(3)),
	rsp_body_truncated Bool COMMENT 'whether the response body is truncated to the stream limit prefix',
	rsp_body_skipped Bool COMMENT 'whether the response body is not stored in S3 because of a missing S3 client',
	req_start DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the first request frame' CODEC(DoubleDelta, ZSTD(3)),
	req_end DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the last request frame' CODEC(DoubleDelta, ZSTD(3)),
	rsp_start DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the first response frame' CODEC(DoubleDelta, ZSTD(3)),
	rsp_end DateTime64(6, 'UTC') COMMENT 'the capture timestamp of the last response frame' CODEC(DoubleDelta, ZSTD(3)),
	req_duration_ms Float64 COMMENT 'the milliseconds spent sending the request' CODEC(ZSTD(3)),
	rsp_duration_ms Float64 COMMENT 'the milliseconds spent sending the response' CODEC(ZSTD(3)),
	ttfb_ms Float64 COMMENT 'the time to first byte in milliseconds' CODEC(ZSTD(3)),
	duration_ms Float64 COMMENT 'the total transaction duration in milliseconds' CODEC(ZSTD(3)),
	timing_valid Bool COMMENT 'whether the timing fields are reliable; false means the four duration values are placeholders',
	frame_count UInt32 COMMENT 'the frame count related to the stream in both directions' CODEC(ZSTD(3)),
	data_frame_count UInt32 COMMENT 'the DATA frame count related to the stream in both directions' CODEC(ZSTD(3)),
	header_block_count UInt32 COMMENT 'the header block count of the stream including CONTINUATION completions' CODEC(ZSTD(3)),
	client_settings String COMMENT 'the JSON summary of the client SETTINGS frame, mapping parameter name to its raw values' CODEC(ZSTD(3)),
	server_settings String COMMENT 'the JSON summary of the server SETTINGS frame, mapping parameter name to its raw values' CODEC(ZSTD(3)),
	api_id FixedString(16) COMMENT 'the id of the API method node the stream is recognized as, empty when not recognized' CODEC(ZSTD(3)),
	api String COMMENT 'the API path template (with endpoint) the stream is recognized as, empty when not recognized' CODEC(ZSTD(3)),
	api_confidence Float64 COMMENT 'the recognition confidence between 0 and 1, 0 when not recognized' CODEC(ZSTD(3)),
	api_batch UInt32 COMMENT 'the API tree batch used by the recognition, for correlation with http_api_nodes and http_api_meta' CODEC(ZSTD(3)),
	client_id String COMMENT 'the client identity extracted by the tenant identity rules, anonymous when not identified' CODEC(ZSTD(3)),
	user_id String COMMENT 'the user identity extracted by the tenant identity rules, anonymous when not identified' CODEC(ZSTD(3)),
	fp_tcp_client_os String COMMENT 'the passive fingerprint guessed OS of the TCP client' CODEC(ZSTD(3)),
	fp_tcp_client_os_quality Float64 COMMENT 'the match quality of the client OS fingerprint' CODEC(ZSTD(3)),
	fp_tcp_client_sig String COMMENT 'the passive fingerprint signature of the TCP client' CODEC(ZSTD(3)),
	fp_tcp_server_os String COMMENT 'the passive fingerprint guessed OS of the TCP server' CODEC(ZSTD(3)),
	fp_tcp_server_os_quality Float64 COMMENT 'the match quality of the server OS fingerprint' CODEC(ZSTD(3)),
	fp_tcp_server_sig String COMMENT 'the passive fingerprint signature of the TCP server' CODEC(ZSTD(3)),
	fp_tcp_mtu UInt16 COMMENT 'the MTU derived from the TCP passive fingerprint' CODEC(ZSTD(3)),
	fp_tcp_handshake_captured Bool COMMENT 'whether a handshake sample (SYN or SYN-ACK) is captured for the flow' CODEC(ZSTD(3)),
	fp_http_browser String COMMENT 'the guessed browser from the HTTP fingerprint' CODEC(ZSTD(3)),
	fp_http_browser_quality Float64 COMMENT 'the match quality of the guessed browser' CODEC(ZSTD(3)),
	fp_http_server String COMMENT 'the guessed server from the HTTP fingerprint' CODEC(ZSTD(3)),
	fp_http_server_quality Float64 COMMENT 'the match quality of the guessed server' CODEC(ZSTD(3)),
	fp_http_language String COMMENT 'the guessed language from the HTTP fingerprint' CODEC(ZSTD(3)),
	fp_device_guess String COMMENT 'the guessed device category from the HTTP fingerprint' CODEC(ZSTD(3)),
	tags Array(String) COMMENT 'the deduplicated and sorted risk tags of the stream',
	tag_rules String COMMENT 'the tag rule provenance of the stream: tag -> rule ids, stored as a JSON text' CODEC(ZSTD(3)),
	INDEX idx_http2_transports_id id TYPE bloom_filter(0.01) GRANULARITY 4,
	CONSTRAINT ck_http2_transports_method_not_empty CHECK method != '',
	CONSTRAINT ck_http2_transports_client_id_not_empty CHECK client_id != '',
	CONSTRAINT ck_http2_transports_user_id_not_empty CHECK user_id != '',
	INDEX idx_http2_transports_client_ip client_ip TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http2_transports_server_ip server_ip TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http2_transports_tcp_stream_id tcp_stream_id TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_http2_transports_authority authority TYPE bloom_filter(0.02) GRANULARITY 4,
	INDEX idx_http2_transports_path path TYPE bloom_filter(0.01) GRANULARITY 4,
	INDEX idx_http2_transports_method method TYPE set(32) GRANULARITY 1,
	INDEX idx_http2_transports_rsp_status_code rsp_status_code TYPE set(64) GRANULARITY 1
) ENGINE = MergeTree()
ORDER BY (
	timestamp,
	tenant,
	client_port,
	server_port,
	ip_version,
	client_ip,
	server_ip
)
PARTITION BY toStartOfHour(created_at)
TTL toDateTime(created_at) + INTERVAL 180 DAY DELETE;

CREATE TABLE IF NOT EXISTS http_api_meta (
	batch UInt32 COMMENT 'the hour batch the API meta belongs to' CODEC(ZSTD(3)),
	tenant LowCardinality(String) COMMENT 'the tenant the API meta belongs to' CODEC(ZSTD(3)),
	protocol LowCardinality(String) COMMENT 'the protocol of the API, http1 for HTTP/1.x and http2 for HTTP/2' CODEC(ZSTD(3)),
	id FixedString(16) COMMENT 'the id of the API meta' CODEC(ZSTD(3)),
	method LowCardinality(String) COMMENT 'the HTTP method of the API' CODEC(ZSTD(3)),
	api String COMMENT 'the API path' CODEC(ZSTD(3)),
	hits UInt64 COMMENT 'the hit count of the API' CODEC(ZSTD(3)),
	status_codes Array(UInt64) COMMENT 'the array of the status codes of the API' CODEC(ZSTD(3)),
	create_time DateTime64(6, 'UTC') COMMENT 'the time the API meta is created' CODEC(DoubleDelta, ZSTD(3)),
	last_hit_time DateTime64(6, 'UTC') COMMENT 'the time of the last hit of the API' CODEC(DoubleDelta, ZSTD(3)),
	CONSTRAINT ck_http_api_meta_tenant_not_empty CHECK tenant != '',
	CONSTRAINT ck_http_api_meta_protocol_not_empty CHECK protocol != '',
	CONSTRAINT ck_http_api_meta_method_not_empty CHECK method != '',
	CONSTRAINT ck_http_api_meta_api_not_empty CHECK api != ''
) ENGINE = MergeTree()
ORDER BY (protocol, api, method, status_codes)
PARTITION BY batch
TTL toDateTime(batch * 3600) + INTERVAL 24 HOUR DELETE;

CREATE TABLE IF NOT EXISTS http_api_nodes (
	batch UInt32 COMMENT 'the hour batch the API node belongs to' CODEC(ZSTD(3)),
	id FixedString(16) COMMENT 'the id of the API node' CODEC(ZSTD(3)),
	parent FixedString(16) COMMENT 'the parent id of the API node' CODEC(ZSTD(3)),
	sequence UInt32 COMMENT 'the sequence of the API node' CODEC(ZSTD(3)),
	n_type UInt64 COMMENT 'the node type of the API node' CODEC(ZSTD(3)),
	v_type UInt64 COMMENT 'the value type of the API node' CODEC(ZSTD(3)),
	key String COMMENT 'the key of the API node' CODEC(ZSTD(3)),
	depth UInt64 COMMENT 'the depth of the API node in the tree' CODEC(ZSTD(3)),
	hits UInt64 COMMENT 'the hit count of the API node' CODEC(ZSTD(3)),
	variants String COMMENT 'the variants of the API node' CODEC(ZSTD(3)),
	create_time DateTime64(6, 'UTC') COMMENT 'the time the API node is created' CODEC(DoubleDelta, ZSTD(3)),
	last_hit_time DateTime64(6, 'UTC') COMMENT 'the time of the last hit of the API node' CODEC(DoubleDelta, ZSTD(3)),
	childs_popularity_n String COMMENT 'the count of the children popularity statistics of the node' CODEC(ZSTD(3)),
	childs_popularity_line_sum String COMMENT 'the line sum of the children popularity statistics of the node' CODEC(ZSTD(3)),
	childs_popularity_square_sum String COMMENT 'the square sum of the children popularity statistics of the node' CODEC(ZSTD(3)),
	childs_dispersion_n String COMMENT 'the count of the children dispersion statistics of the node' CODEC(ZSTD(3)),
	childs_dispersion_line_sum String COMMENT 'the line sum of the children dispersion statistics of the node' CODEC(ZSTD(3)),
	childs_dispersion_square_sum String COMMENT 'the square sum of the children dispersion statistics of the node' CODEC(ZSTD(3)),
	childs_concentration_n String COMMENT 'the count of the children concentration statistics of the node' CODEC(ZSTD(3)),
	childs_concentration_line_sum String COMMENT 'the line sum of the children concentration statistics of the node' CODEC(ZSTD(3)),
	childs_concentration_square_sum String COMMENT 'the square sum of the children concentration statistics of the node' CODEC(ZSTD(3))
) ENGINE = MergeTree()
ORDER BY (sequence)
PARTITION BY batch
TTL toDateTime(batch * 3600) + INTERVAL 24 HOUR DELETE;

-- API 树 head 快照（http_api_meta_head / http_api_nodes_head）及其 staging 已迁移到
-- PostgreSQL（见 internal/migrations/core/001_init.sql）。既有部署中的物理表
-- 与数据保留，供后续人工搬运；全新安装不再创建这些遗留表。历史批次表
-- http_api_meta / http_api_nodes 仍留在本库，保持 24 小时 TTL。

-- tag_summings is partitioned by day: with a 30-day TTL the active partition count stays
-- bounded (~31), avoiding the part explosion caused by hourly partitions over the same window.
CREATE TABLE IF NOT EXISTS tag_summings (
	tenant LowCardinality(String) COMMENT 'the tenant of the aggregation, the primary multi-tenant grouping dimension' CODEC(ZSTD(3)),
	minute DateTime64(6, 'UTC') COMMENT 'the minute aligned start time of the aggregation window' CODEC(DoubleDelta, ZSTD(3)),
	model String COMMENT 'the target model type key of the tags, e.g. zhongkuisec.com/zhongkui/internal/models/network.HttpTransport' CODEC(ZSTD(3)),
	dimension String COMMENT 'the tag dimension type, e.g. fpTcpClientSig' CODEC(ZSTD(3)),
	item String COMMENT 'the concrete value of the tag dimension' CODEC(ZSTD(3)),
	client_id String COMMENT 'the client identity of the aggregation group, anonymous when the transport was not identified' CODEC(ZSTD(3)),
	user_id String COMMENT 'the user identity of the aggregation group, anonymous when the transport was not identified' CODEC(ZSTD(3)),
	tags Array(String) COMMENT 'the deduplicated and sorted tag array of the aggregation',
	tag_rules String COMMENT 'reserved for the shared tags column group; always empty for summaries' CODEC(ZSTD(3)),
	cnt UInt32 COMMENT 'the hit count of the tags, summed by SummingMergeTree',
	ids Array(UUID) COMMENT 'the record id list of the aggregation group, collected by the materialized view via groupArray(id), concatenated on SummingMergeTree merges',
	CONSTRAINT ck_tag_summings_model_not_empty CHECK model != '',
	CONSTRAINT ck_tag_summings_dimension_not_empty CHECK dimension != '',
	CONSTRAINT ck_tag_summings_client_id_not_empty CHECK client_id != '',
	CONSTRAINT ck_tag_summings_user_id_not_empty CHECK user_id != ''
) ENGINE = SummingMergeTree()
ORDER BY (tenant, minute, model, dimension, item, client_id, user_id, tags)
PARTITION BY toDate(minute)
TTL toDateTime(minute) + INTERVAL 30 DAY DELETE;

-- Tag aggregation materialized view: aggregates HttpTransport tag hit counts by tenant + minute + target model + dimension + value + client identity + user identity + tag combination
-- tenant is passed through from http_transports.tenant to isolate tenant aggregations
-- dimension/item are expanded from the client/server fingerprint columns, the API recognition result and the identity
-- columns: dimension is the camelCase field identifier (fpTcpClientSig/fpTcpServerSig/api/clientId/userId, matching the
-- gorm JSON field names), item is the field value (for api the item is the request method concatenated with the API path
-- template, e.g. "GET /api.example.com:443/users/<int>"; for clientId / userId the item is the identity value, where the
-- anonymous fallback groups all unidentified transports into one item)
-- rows with empty fingerprint values and rows without a recognized API are filtered before the ARRAY JOIN expansion
-- (arrayFilter applies to the tuple array); client_id / user_id are never empty (anonymous fallback), so the identity
-- dimensions always expand
-- client_id / user_id are also passed through to the target and grouped, so the identity axes stay available for the
-- event detection sub-grouping (see tag_event_conditions.subdivide_client_id / subdivide_user_id)
-- rows with no tags after deduplication are excluded to avoid meaningless empty-tag statistics
-- ids collects the original http_transports IDs under each aggregation group; it has the same length as cnt and is
-- concatenated during merges, preserving traceability from aggregations back to original records
CREATE MATERIALIZED VIEW IF NOT EXISTS http_transports_2_tag_summings_mv
TO tag_summings
AS
SELECT
	tenant,
	toStartOfMinute(timestamp) AS minute,
	'zhongkuisec.com/zhongkui/internal/models/network.HttpTransport' AS model,
	sig.1 AS dimension,
	sig.2 AS item,
	client_id,
	user_id,
	arraySort(arrayDistinct(tags)) AS tags,
	toUInt32(count()) AS cnt,
	groupArray(id) AS ids
FROM http_transports
ARRAY JOIN arrayFilter(x -> x.2 != '', [
	('fpTcpClientSig', fp_tcp_client_sig),
	('fpTcpServerSig', fp_tcp_server_sig),
	('api', if(api = '', '', concat(method, ' ', api))),
	('clientId', client_id),
	('userId', user_id)
]) AS sig
WHERE length(tags) > 0
GROUP BY tenant, minute, model, dimension, item, client_id, user_id, tags;

-- Tag aggregation materialized view for plaintext HTTP/2 streams: same structure as
-- http_transports_2_tag_summings_mv, differing only in the source table and the model literal
-- (zhongkuisec.com/zhongkui/internal/models/network.Http2Transport), so h1 and h2 tag hits stay
-- in separate model groups of tag_summings and never mix in dimension / fingerprint / tag statistics.
-- dimension/item are expanded from the client/server fingerprint columns, the API recognition result and the identity
-- columns: for api the item is the request method concatenated with the API path template (h2 takes method from the
-- :method pseudo header and api from the same recognition result as h1); for clientId / userId the item is the identity
-- value, where the anonymous fallback groups all unidentified streams into one item
-- rows with empty fingerprint values and rows without a recognized API are filtered before the ARRAY JOIN expansion
-- client_id / user_id are also passed through to the target and grouped, so the identity axes stay available for the
-- event detection sub-grouping
-- rows with no tags after deduplication are excluded to avoid meaningless empty-tag statistics
CREATE MATERIALIZED VIEW IF NOT EXISTS http2_transports_2_tag_summings_mv
TO tag_summings
AS
SELECT
	tenant,
	toStartOfMinute(timestamp) AS minute,
	'zhongkuisec.com/zhongkui/internal/models/network.Http2Transport' AS model,
	sig.1 AS dimension,
	sig.2 AS item,
	client_id,
	user_id,
	arraySort(arrayDistinct(tags)) AS tags,
	toUInt32(count()) AS cnt,
	groupArray(id) AS ids
FROM http2_transports
ARRAY JOIN arrayFilter(x -> x.2 != '', [
	('fpTcpClientSig', fp_tcp_client_sig),
	('fpTcpServerSig', fp_tcp_server_sig),
	('api', if(api = '', '', concat(method, ' ', api))),
	('clientId', client_id),
	('userId', user_id)
]) AS sig
WHERE length(tags) > 0
GROUP BY tenant, minute, model, dimension, item, client_id, user_id, tags;

-- Generic dimension rollup: daily aggregates of tag_summings for every dimension
-- (fingerprints, api and future dimensions), retained for 180 days.
-- It deliberately excludes the tag array and the per-hit ids so that the row size
-- stays small and list / summary queries never touch the minute-level detail table.
CREATE TABLE IF NOT EXISTS dimension_summings (
	tenant LowCardinality(String) COMMENT 'the tenant the aggregation belongs to' CODEC(ZSTD(3)),
	model String COMMENT 'the target model type key, e.g. zhongkuisec.com/zhongkui/internal/models/network.HttpTransport' CODEC(ZSTD(3)),
	dimension String COMMENT 'the dimension type, e.g. fpTcpClientSig / fpTcpServerSig / api' CODEC(ZSTD(3)),
	item String COMMENT 'the concrete value of the dimension' CODEC(ZSTD(3)),
	day Date COMMENT 'the day aligned bucket of the aggregation' CODEC(ZSTD(3)),
	hits SimpleAggregateFunction(sum, UInt64) COMMENT 'the summed hit count of the dimension value on that day',
	first_minute SimpleAggregateFunction(min, DateTime64(6, 'UTC')) COMMENT 'the earliest hit minute of the dimension value on that day',
	last_minute SimpleAggregateFunction(max, DateTime64(6, 'UTC')) COMMENT 'the latest hit minute of the dimension value on that day',
	CONSTRAINT ck_dimension_summings_model_not_empty CHECK model != '',
	CONSTRAINT ck_dimension_summings_dimension_not_empty CHECK dimension != ''
) ENGINE = AggregatingMergeTree()
ORDER BY (tenant, model, dimension, item, day)
PARTITION BY toYYYYMMDD(day)
TTL day + INTERVAL 180 DAY DELETE;

-- One row per (tenant, model, dimension, item, day) after merges. The view reacts only to
-- inserts of tag_summings; TTL deletion of the source does not rewrite this table.
CREATE MATERIALIZED VIEW IF NOT EXISTS tag_summings_2_dimension_summings_mv
TO dimension_summings
AS
SELECT
	tenant,
	model,
	dimension,
	item,
	toDate(minute) AS day,
	toUInt64(sum(cnt)) AS hits,
	min(minute) AS first_minute,
	max(minute) AS last_minute
FROM tag_summings
GROUP BY tenant, model, dimension, item, day;

-- OTLP 指标接收端（zki run otel）落库的指标明细表：一行一个数据点。
-- 计数器与直方图按 delta 时序写入，使任意时间窗口求和都不会重复计数；
-- 按天分区，配合 30 天 TTL 让活跃分区数保持在有界范围内。
CREATE TABLE IF NOT EXISTS otel_metric_points (
	tenant LowCardinality(String) COMMENT '指标所属租户，平台级指标为空串' CODEC(ZSTD(3)),
	service_name LowCardinality(String) COMMENT '进程角色，如 web / worker / grpc / capture' CODEC(ZSTD(3)),
	scope LowCardinality(String) COMMENT '产生指标的 instrumentation scope 名称' CODEC(ZSTD(3)),
	metric_name LowCardinality(String) COMMENT '指标名' CODEC(ZSTD(3)),
	metric_type LowCardinality(String) COMMENT '指标类型，取值为 counter / gauge / histogram' CODEC(ZSTD(3)),
	unit LowCardinality(String) COMMENT '指标单位' CODEC(ZSTD(3)),
	attributes String COMMENT '属性集合，以 JSON 对象字符串存储，避免 ClickHouse Map 与 GORM 序列化的不确定性' CODEC(ZSTD(3)),
	timestamp DateTime64(6, 'UTC') COMMENT '数据点的记录时间' CODEC(DoubleDelta, ZSTD(3)),
	value Float64 COMMENT 'counter / gauge 的值，histogram 取样本总和' CODEC(ZSTD(3)),
	value_count UInt64 COMMENT 'histogram 的样本计数，非 histogram 为 0' CODEC(ZSTD(3)),
	value_sum Float64 COMMENT 'histogram 的样本总和，非 histogram 为 0' CODEC(ZSTD(3)),
	bucket_counts Array(UInt64) COMMENT 'histogram 各桶的计数，非 histogram 为空数组',
	explicit_bounds Array(Float64) COMMENT 'histogram 各桶的上界，非 histogram 为空数组',
	created_at DateTime64(6, 'UTC') COMMENT '记录写入时间' CODEC(DoubleDelta, ZSTD(3))
) ENGINE = MergeTree()
ORDER BY (tenant, metric_name, timestamp)
PARTITION BY toDate(timestamp)
TTL toDateTime(timestamp) + INTERVAL 30 DAY DELETE;

-- +goose Down
DROP TABLE IF EXISTS packet_ethernets;
DROP TABLE IF EXISTS packet_linux_slls;
DROP TABLE IF EXISTS packet_linux_sll2s;
DROP TABLE IF EXISTS packet_ppps;
DROP TABLE IF EXISTS packet_dot11s;
DROP TABLE IF EXISTS packet_ipv4;
DROP TABLE IF EXISTS packet_ipv6;
DROP TABLE IF EXISTS packet_ipv4_tcps;
DROP TABLE IF EXISTS packet_ipv6_tcps;
DROP TABLE IF EXISTS packet_ipv4_udps;
DROP TABLE IF EXISTS packet_ipv6_udps;
DROP TABLE IF EXISTS network_stacks;
DROP TABLE IF EXISTS http_transports;
DROP TABLE IF EXISTS http2_transports;
DROP TABLE IF EXISTS http_api_meta;
DROP TABLE IF EXISTS http_api_nodes;
DROP VIEW IF EXISTS http_transports_2_tag_summings_mv;
DROP VIEW IF EXISTS http2_transports_2_tag_summings_mv;
DROP VIEW IF EXISTS tag_summings_2_dimension_summings_mv;
DROP TABLE IF EXISTS tag_summings;
DROP TABLE IF EXISTS dimension_summings;
DROP TABLE IF EXISTS otel_metric_points;
