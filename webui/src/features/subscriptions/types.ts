export type SubscriptionUserinfo = {
  upload?: number;
  download?: number;
  total?: number;
  expire?: string;
  never_expires?: boolean;
};

export type Subscription = {
  id: string;
  name: string;
  source_type: "remote" | "local";
  url: string;
  content: string;
  update_interval: string;
  node_count: number;
  healthy_node_count: number;
  ephemeral: boolean;
  incremental_alive_nodes: boolean;
  chain_proxy: boolean;
  chain_relay: boolean;
  ephemeral_node_evict_delay: string;
  enabled: boolean;
  default_routing_disabled: boolean;
  created_at: string;
  last_checked?: string;
  last_updated?: string;
  last_error?: string;
  userinfo?: SubscriptionUserinfo;
};

export type PageResponse<T> = {
  items: T[];
  total: number;
  limit: number;
  offset: number;
};

export type SubscriptionCreateInput = {
  name: string;
  source_type?: "remote" | "local";
  url?: string;
  content?: string;
  update_interval?: string;
  enabled?: boolean;
  default_routing_disabled?: boolean;
  ephemeral?: boolean;
  incremental_alive_nodes?: boolean;
  chain_proxy?: boolean;
  chain_relay?: boolean;
  ephemeral_node_evict_delay?: string;
};

export type SubscriptionUpdateInput = {
  name?: string;
  url?: string;
  content?: string;
  update_interval?: string;
  enabled?: boolean;
  default_routing_disabled?: boolean;
  ephemeral?: boolean;
  incremental_alive_nodes?: boolean;
  chain_proxy?: boolean;
  chain_relay?: boolean;
  ephemeral_node_evict_delay?: string;
};
