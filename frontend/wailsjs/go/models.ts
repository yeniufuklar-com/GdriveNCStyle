export namespace cloudrelay {
	
	export class HealthStatus {
	    ok: boolean;
	    provider: string;
	    version?: string;
	    latency_ms?: number;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new HealthStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.provider = source["provider"];
	        this.version = source["version"];
	        this.latency_ms = source["latency_ms"];
	        this.error = source["error"];
	    }
	}
	export class RelayActiveItemInfo {
	    id: number;
	    src_rel_path: string;
	    dst_rel_path: string;
	    name: string;
	    size: number;
	    bytes_transferred: number;
	
	    static createFrom(source: any = {}) {
	        return new RelayActiveItemInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.src_rel_path = source["src_rel_path"];
	        this.dst_rel_path = source["dst_rel_path"];
	        this.name = source["name"];
	        this.size = source["size"];
	        this.bytes_transferred = source["bytes_transferred"];
	    }
	}
	export class RelayClientInfo {
	    client_id: string;
	    client_name: string;
	    // Go type: time
	    last_seen_at: any;
	    active_jobs: number;
	
	    static createFrom(source: any = {}) {
	        return new RelayClientInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.client_id = source["client_id"];
	        this.client_name = source["client_name"];
	        this.last_seen_at = this.convertValues(source["last_seen_at"], null);
	        this.active_jobs = source["active_jobs"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RelayItemInfo {
	    id: number;
	    job_id: string;
	    src_rel_path: string;
	    dst_rel_path: string;
	    name: string;
	    is_dir: boolean;
	    size: number;
	    status: string;
	    bytes_transferred: number;
	    remote_job_id?: number;
	    error?: string;
	    attempts: number;
	    // Go type: time
	    updated_at: any;
	
	    static createFrom(source: any = {}) {
	        return new RelayItemInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.job_id = source["job_id"];
	        this.src_rel_path = source["src_rel_path"];
	        this.dst_rel_path = source["dst_rel_path"];
	        this.name = source["name"];
	        this.is_dir = source["is_dir"];
	        this.size = source["size"];
	        this.status = source["status"];
	        this.bytes_transferred = source["bytes_transferred"];
	        this.remote_job_id = source["remote_job_id"];
	        this.error = source["error"];
	        this.attempts = source["attempts"];
	        this.updated_at = this.convertValues(source["updated_at"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RelayJobInfo {
	    id: string;
	    idempotency_key?: string;
	    client_id: string;
	    client_name?: string;
	    op_type: string;
	    conflict_policy: string;
	    priority: number;
	    status: string;
	    scan_mode: string;
	    target_dir?: string;
	    source_label?: string;
	    target_label?: string;
	    host_key?: string;
	    drive_account_key?: string;
	    total_items: number;
	    completed_items: number;
	    skipped_items: number;
	    failed_items: number;
	    total_bytes: number;
	    transferred_bytes: number;
	    active_items?: RelayActiveItemInfo[];
	    last_completed_path?: string;
	    last_scanned_path?: string;
	    pause_reason?: string;
	    // Go type: time
	    resume_after?: any;
	    last_error?: string;
	    has_credentials: boolean;
	    credentials_expired: boolean;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	
	    static createFrom(source: any = {}) {
	        return new RelayJobInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.idempotency_key = source["idempotency_key"];
	        this.client_id = source["client_id"];
	        this.client_name = source["client_name"];
	        this.op_type = source["op_type"];
	        this.conflict_policy = source["conflict_policy"];
	        this.priority = source["priority"];
	        this.status = source["status"];
	        this.scan_mode = source["scan_mode"];
	        this.target_dir = source["target_dir"];
	        this.source_label = source["source_label"];
	        this.target_label = source["target_label"];
	        this.host_key = source["host_key"];
	        this.drive_account_key = source["drive_account_key"];
	        this.total_items = source["total_items"];
	        this.completed_items = source["completed_items"];
	        this.skipped_items = source["skipped_items"];
	        this.failed_items = source["failed_items"];
	        this.total_bytes = source["total_bytes"];
	        this.transferred_bytes = source["transferred_bytes"];
	        this.active_items = this.convertValues(source["active_items"], RelayActiveItemInfo);
	        this.last_completed_path = source["last_completed_path"];
	        this.last_scanned_path = source["last_scanned_path"];
	        this.pause_reason = source["pause_reason"];
	        this.resume_after = this.convertValues(source["resume_after"], null);
	        this.last_error = source["last_error"];
	        this.has_credentials = source["has_credentials"];
	        this.credentials_expired = source["credentials_expired"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RelayJobStatusCounts {
	    running: number;
	    pending: number;
	    completed: number;
	    skipped: number;
	    failed: number;
	
	    static createFrom(source: any = {}) {
	        return new RelayJobStatusCounts(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.pending = source["pending"];
	        this.completed = source["completed"];
	        this.skipped = source["skipped"];
	        this.failed = source["failed"];
	    }
	}
	export class RelayJobSummaryResponse {
	    job: RelayJobInfo;
	    counts: RelayJobStatusCounts;
	    active: RelayItemInfo[];
	    recent_completed: RelayItemInfo[];
	    upcoming: RelayItemInfo[];
	    failed: RelayItemInfo[];
	
	    static createFrom(source: any = {}) {
	        return new RelayJobSummaryResponse(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.job = this.convertValues(source["job"], RelayJobInfo);
	        this.counts = this.convertValues(source["counts"], RelayJobStatusCounts);
	        this.active = this.convertValues(source["active"], RelayItemInfo);
	        this.recent_completed = this.convertValues(source["recent_completed"], RelayItemInfo);
	        this.upcoming = this.convertValues(source["upcoming"], RelayItemInfo);
	        this.failed = this.convertValues(source["failed"], RelayItemInfo);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RelaySupervisorStatusResponse {
	    active: boolean;
	    password_version: number;
	    remember: boolean;
	    admin_same_as_supervisor: boolean;
	
	    static createFrom(source: any = {}) {
	        return new RelaySupervisorStatusResponse(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.active = source["active"];
	        this.password_version = source["password_version"];
	        this.remember = source["remember"];
	        this.admin_same_as_supervisor = source["admin_same_as_supervisor"];
	    }
	}

}

export namespace config {
	
	export class CloudRelayConfig {
	    enabled: boolean;
	    provider: string;
	    endpoint_url?: string;
	    username?: string;
	    password?: string;
	    password_set?: boolean;
	    clear_password?: boolean;
	    ca_cert_pem?: string;
	    max_concurrent_transfers: number;
	    ftps_allow_self_signed: boolean;
	    client_id?: string;
	    client_name?: string;
	    supervisor_token?: string;
	    supervisor_active?: boolean;
	    supervisor_remember?: boolean;
	    clear_supervisor_token?: boolean;
	    last_relay_event_seq?: number;
	
	    static createFrom(source: any = {}) {
	        return new CloudRelayConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabled = source["enabled"];
	        this.provider = source["provider"];
	        this.endpoint_url = source["endpoint_url"];
	        this.username = source["username"];
	        this.password = source["password"];
	        this.password_set = source["password_set"];
	        this.clear_password = source["clear_password"];
	        this.ca_cert_pem = source["ca_cert_pem"];
	        this.max_concurrent_transfers = source["max_concurrent_transfers"];
	        this.ftps_allow_self_signed = source["ftps_allow_self_signed"];
	        this.client_id = source["client_id"];
	        this.client_name = source["client_name"];
	        this.supervisor_token = source["supervisor_token"];
	        this.supervisor_active = source["supervisor_active"];
	        this.supervisor_remember = source["supervisor_remember"];
	        this.clear_supervisor_token = source["clear_supervisor_token"];
	        this.last_relay_event_seq = source["last_relay_event_seq"];
	    }
	}
	export class ShareServiceConfig {
	    enabled: boolean;
	    auto_start_on_boot: boolean;
	    auto_restart_on_crash: boolean;
	    restart_delay_sec: number;
	    graceful_drain_sec: number;
	    ipc_port?: number;
	    rate_limit_per_min: number;
	    brute_force_threshold: number;
	    brute_force_ban_min: number;
	    ip_allowlist?: string[];
	    ip_blocklist?: string[];
	    tunnel_watchdog_sec: number;
	    log_level: string;
	    log_retention_days: number;
	    log_max_size_mb: number;
	    mail_enabled: boolean;
	    smtp_host?: string;
	    smtp_port: number;
	    smtp_security: string;
	    smtp_username?: string;
	    smtp_password?: string;
	    smtp_password_set?: boolean;
	    clear_smtp_password?: boolean;
	    mail_from?: string;
	    mail_recipients?: string;
	    report_schedule: string;
	    report_time_hhmm: string;
	    report_weekday: number;
	    report_interval_hours: number;
	    attach_log_file: boolean;
	    attach_log_max_kb: number;
	    alert_on_security: boolean;
	    alert_on_service_lifecycle: boolean;
	    alert_on_tunnel_drop: boolean;
	    alert_on_share_exhausted: boolean;
	    alert_cooldown_min: number;
	
	    static createFrom(source: any = {}) {
	        return new ShareServiceConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabled = source["enabled"];
	        this.auto_start_on_boot = source["auto_start_on_boot"];
	        this.auto_restart_on_crash = source["auto_restart_on_crash"];
	        this.restart_delay_sec = source["restart_delay_sec"];
	        this.graceful_drain_sec = source["graceful_drain_sec"];
	        this.ipc_port = source["ipc_port"];
	        this.rate_limit_per_min = source["rate_limit_per_min"];
	        this.brute_force_threshold = source["brute_force_threshold"];
	        this.brute_force_ban_min = source["brute_force_ban_min"];
	        this.ip_allowlist = source["ip_allowlist"];
	        this.ip_blocklist = source["ip_blocklist"];
	        this.tunnel_watchdog_sec = source["tunnel_watchdog_sec"];
	        this.log_level = source["log_level"];
	        this.log_retention_days = source["log_retention_days"];
	        this.log_max_size_mb = source["log_max_size_mb"];
	        this.mail_enabled = source["mail_enabled"];
	        this.smtp_host = source["smtp_host"];
	        this.smtp_port = source["smtp_port"];
	        this.smtp_security = source["smtp_security"];
	        this.smtp_username = source["smtp_username"];
	        this.smtp_password = source["smtp_password"];
	        this.smtp_password_set = source["smtp_password_set"];
	        this.clear_smtp_password = source["clear_smtp_password"];
	        this.mail_from = source["mail_from"];
	        this.mail_recipients = source["mail_recipients"];
	        this.report_schedule = source["report_schedule"];
	        this.report_time_hhmm = source["report_time_hhmm"];
	        this.report_weekday = source["report_weekday"];
	        this.report_interval_hours = source["report_interval_hours"];
	        this.attach_log_file = source["attach_log_file"];
	        this.attach_log_max_kb = source["attach_log_max_kb"];
	        this.alert_on_security = source["alert_on_security"];
	        this.alert_on_service_lifecycle = source["alert_on_service_lifecycle"];
	        this.alert_on_tunnel_drop = source["alert_on_tunnel_drop"];
	        this.alert_on_share_exhausted = source["alert_on_share_exhausted"];
	        this.alert_cooldown_min = source["alert_cooldown_min"];
	    }
	}
	export class NCThemeSlot {
	    name: string;
	    colors: Record<string, string>;
	
	    static createFrom(source: any = {}) {
	        return new NCThemeSlot(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.colors = source["colors"];
	    }
	}
	export class RemoteServerProfile {
	    id: string;
	    name: string;
	    protocol: string;
	    host: string;
	    port: number;
	    username: string;
	    password: string;
	    key_path?: string;
	    root_path: string;
	    passive: boolean;
	    tls: boolean;
	    magnet_uri?: string;
	    client_alias?: string;
	    share_url?: string;
	    drive_item_id?: string;
	    drive_resource_key?: string;
	    drive_account_id?: string;
	    drive_owner_email?: string;
	    drive_item_is_file?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new RemoteServerProfile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.protocol = source["protocol"];
	        this.host = source["host"];
	        this.port = source["port"];
	        this.username = source["username"];
	        this.password = source["password"];
	        this.key_path = source["key_path"];
	        this.root_path = source["root_path"];
	        this.passive = source["passive"];
	        this.tls = source["tls"];
	        this.magnet_uri = source["magnet_uri"];
	        this.client_alias = source["client_alias"];
	        this.share_url = source["share_url"];
	        this.drive_item_id = source["drive_item_id"];
	        this.drive_resource_key = source["drive_resource_key"];
	        this.drive_account_id = source["drive_account_id"];
	        this.drive_owner_email = source["drive_owner_email"];
	        this.drive_item_is_file = source["drive_item_is_file"];
	    }
	}
	export class PathSelectionSummary {
	    selectedFiles: number;
	    selectedFolders: number;
	
	    static createFrom(source: any = {}) {
	        return new PathSelectionSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.selectedFiles = source["selectedFiles"];
	        this.selectedFolders = source["selectedFolders"];
	    }
	}
	export class DownloadTargetItem {
	    id: string;
	    name: string;
	    is_folder: boolean;
	    size: number;
	    mime_type: string;
	
	    static createFrom(source: any = {}) {
	        return new DownloadTargetItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.is_folder = source["is_folder"];
	        this.size = source["size"];
	        this.mime_type = source["mime_type"];
	    }
	}
	export class AppConfig {
	    drive_folder_id: string;
	    local_sync_path: string;
	    enable_file_logging: boolean;
	    download_selected_targets?: Record<string, DownloadTargetItem>;
	    upload_target_drive_id: string;
	    upload_target_drive_name: string;
	    upload_local_paths: string[];
	    upload_item_custom_states?: Record<string, any>;
	    upload_path_selections?: Record<string, PathSelectionSummary>;
	    active_tab: string;
	    show_tab_download: boolean;
	    show_tab_upload: boolean;
	    show_tab_compare: boolean;
	    show_tab_gmail: boolean;
	    selected_language: string;
	    gmail_target_drive_folder_id: string;
	    gmail_target_drive_folder_name: string;
	    gmail_grouping_type: string;
	    gmail_allowed_extensions: string;
	    gmail_start_date: string;
	    gmail_end_date: string;
	    gmail_ndays_before: number;
	    gmail_email_filter: string;
	    gmail_process_label_name: string;
	    gmail_save_body_as_image: boolean;
	    download_conflict_mode: string;
	    upload_conflict_mode: string;
	    concurrent_workers: number;
	    max_speed_mbps: number;
	    minimize_to_tray: boolean;
	    enable_notifications: boolean;
	    log_level: string;
	    remote_profiles?: RemoteServerProfile[];
	    nc_theme?: Record<string, string>;
	    nc_theme_slots?: NCThemeSlot[];
	    nc_column_config?: Record<string, any>;
	    nc_conflict_mode?: string;
	    drive_tree_sort_order?: string;
	    log_height?: number;
	    cleanup_empty_created_dirs?: boolean;
	    concurrency_mode: string;
	    progress_auto_hide_sec: number;
	    daily_upload_soft_limit_gb?: number;
	    storage_space_guard?: boolean;
	    strict_idempotent_create?: boolean;
	    api_max_retries?: number;
	    api_max_backoff_seconds?: number;
	    ncshare_public_host?: string;
	    ncshare_fixed_port?: number;
	    ncshare_include_public_ip?: boolean;
	    ncshare_enable_upnp?: boolean;
	    ncshare_cloudflare_token?: string;
	    ncshare_tunnel_provider?: string;
	    ncshare_tailscale_auth_key?: string;
	    ncshare_domain_name?: string;
	    share_service?: ShareServiceConfig;
	    cloud_relay?: CloudRelayConfig;
	
	    static createFrom(source: any = {}) {
	        return new AppConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.drive_folder_id = source["drive_folder_id"];
	        this.local_sync_path = source["local_sync_path"];
	        this.enable_file_logging = source["enable_file_logging"];
	        this.download_selected_targets = this.convertValues(source["download_selected_targets"], DownloadTargetItem, true);
	        this.upload_target_drive_id = source["upload_target_drive_id"];
	        this.upload_target_drive_name = source["upload_target_drive_name"];
	        this.upload_local_paths = source["upload_local_paths"];
	        this.upload_item_custom_states = source["upload_item_custom_states"];
	        this.upload_path_selections = this.convertValues(source["upload_path_selections"], PathSelectionSummary, true);
	        this.active_tab = source["active_tab"];
	        this.show_tab_download = source["show_tab_download"];
	        this.show_tab_upload = source["show_tab_upload"];
	        this.show_tab_compare = source["show_tab_compare"];
	        this.show_tab_gmail = source["show_tab_gmail"];
	        this.selected_language = source["selected_language"];
	        this.gmail_target_drive_folder_id = source["gmail_target_drive_folder_id"];
	        this.gmail_target_drive_folder_name = source["gmail_target_drive_folder_name"];
	        this.gmail_grouping_type = source["gmail_grouping_type"];
	        this.gmail_allowed_extensions = source["gmail_allowed_extensions"];
	        this.gmail_start_date = source["gmail_start_date"];
	        this.gmail_end_date = source["gmail_end_date"];
	        this.gmail_ndays_before = source["gmail_ndays_before"];
	        this.gmail_email_filter = source["gmail_email_filter"];
	        this.gmail_process_label_name = source["gmail_process_label_name"];
	        this.gmail_save_body_as_image = source["gmail_save_body_as_image"];
	        this.download_conflict_mode = source["download_conflict_mode"];
	        this.upload_conflict_mode = source["upload_conflict_mode"];
	        this.concurrent_workers = source["concurrent_workers"];
	        this.max_speed_mbps = source["max_speed_mbps"];
	        this.minimize_to_tray = source["minimize_to_tray"];
	        this.enable_notifications = source["enable_notifications"];
	        this.log_level = source["log_level"];
	        this.remote_profiles = this.convertValues(source["remote_profiles"], RemoteServerProfile);
	        this.nc_theme = source["nc_theme"];
	        this.nc_theme_slots = this.convertValues(source["nc_theme_slots"], NCThemeSlot);
	        this.nc_column_config = source["nc_column_config"];
	        this.nc_conflict_mode = source["nc_conflict_mode"];
	        this.drive_tree_sort_order = source["drive_tree_sort_order"];
	        this.log_height = source["log_height"];
	        this.cleanup_empty_created_dirs = source["cleanup_empty_created_dirs"];
	        this.concurrency_mode = source["concurrency_mode"];
	        this.progress_auto_hide_sec = source["progress_auto_hide_sec"];
	        this.daily_upload_soft_limit_gb = source["daily_upload_soft_limit_gb"];
	        this.storage_space_guard = source["storage_space_guard"];
	        this.strict_idempotent_create = source["strict_idempotent_create"];
	        this.api_max_retries = source["api_max_retries"];
	        this.api_max_backoff_seconds = source["api_max_backoff_seconds"];
	        this.ncshare_public_host = source["ncshare_public_host"];
	        this.ncshare_fixed_port = source["ncshare_fixed_port"];
	        this.ncshare_include_public_ip = source["ncshare_include_public_ip"];
	        this.ncshare_enable_upnp = source["ncshare_enable_upnp"];
	        this.ncshare_cloudflare_token = source["ncshare_cloudflare_token"];
	        this.ncshare_tunnel_provider = source["ncshare_tunnel_provider"];
	        this.ncshare_tailscale_auth_key = source["ncshare_tailscale_auth_key"];
	        this.ncshare_domain_name = source["ncshare_domain_name"];
	        this.share_service = this.convertValues(source["share_service"], ShareServiceConfig);
	        this.cloud_relay = this.convertValues(source["cloud_relay"], CloudRelayConfig);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class CompareFavoritePair {
	    id?: string;
	    localPath: string;
	    driveFolderId?: string;
	    driveFolderName?: string;
	    driveID?: string;
	    drivePath?: string;
	    label?: string;
	    createdAt?: number;
	    left_kind?: string;
	    left_path?: string;
	    right_kind?: string;
	    right_path?: string;
	    left_drive_id?: string;
	    right_drive_id?: string;
	
	    static createFrom(source: any = {}) {
	        return new CompareFavoritePair(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.localPath = source["localPath"];
	        this.driveFolderId = source["driveFolderId"];
	        this.driveFolderName = source["driveFolderName"];
	        this.driveID = source["driveID"];
	        this.drivePath = source["drivePath"];
	        this.label = source["label"];
	        this.createdAt = source["createdAt"];
	        this.left_kind = source["left_kind"];
	        this.left_path = source["left_path"];
	        this.right_kind = source["right_kind"];
	        this.right_path = source["right_path"];
	        this.left_drive_id = source["left_drive_id"];
	        this.right_drive_id = source["right_drive_id"];
	    }
	}
	
	export class NCFavoriteItem {
	    id?: string;
	    path: string;
	    source: string;
	    title?: string;
	    addedAt?: number;
	    hitCount?: number;
	    lastUsedAt?: number;
	    useCount?: number;
	    lastUsed?: number;
	
	    static createFrom(source: any = {}) {
	        return new NCFavoriteItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.path = source["path"];
	        this.source = source["source"];
	        this.title = source["title"];
	        this.addedAt = source["addedAt"];
	        this.hitCount = source["hitCount"];
	        this.lastUsedAt = source["lastUsedAt"];
	        this.useCount = source["useCount"];
	        this.lastUsed = source["lastUsed"];
	    }
	}
	export class FavoritesData {
	    nc_favorites: NCFavoriteItem[];
	    compare_favorites: CompareFavoritePair[];
	
	    static createFrom(source: any = {}) {
	        return new FavoritesData(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.nc_favorites = this.convertValues(source["nc_favorites"], NCFavoriteItem);
	        this.compare_favorites = this.convertValues(source["compare_favorites"], CompareFavoritePair);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	
	
	
	export class SearchAlias {
	    name: string;
	    patterns: string[];
	
	    static createFrom(source: any = {}) {
	        return new SearchAlias(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.patterns = source["patterns"];
	    }
	}

}

export namespace dropbox {
	
	export class AccountProfile {
	    id: string;
	    access_mode: string;
	    email: string;
	    display_name: string;
	    account_type?: string;
	    avatar_url?: string;
	    storage_used: number;
	    storage_total: number;
	    token_path: string;
	    app_key?: string;
	
	    static createFrom(source: any = {}) {
	        return new AccountProfile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.access_mode = source["access_mode"];
	        this.email = source["email"];
	        this.display_name = source["display_name"];
	        this.account_type = source["account_type"];
	        this.avatar_url = source["avatar_url"];
	        this.storage_used = source["storage_used"];
	        this.storage_total = source["storage_total"];
	        this.token_path = source["token_path"];
	        this.app_key = source["app_key"];
	    }
	}
	export class IntegrationStatus {
	    full_configured: boolean;
	    app_folder_configured: boolean;
	    full_source: string;
	    app_folder_source: string;
	    full_key: string;
	    app_folder_key: string;
	    keys_error: string;
	    redirect_url: string;
	    scopes: string[];
	
	    static createFrom(source: any = {}) {
	        return new IntegrationStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.full_configured = source["full_configured"];
	        this.app_folder_configured = source["app_folder_configured"];
	        this.full_source = source["full_source"];
	        this.app_folder_source = source["app_folder_source"];
	        this.full_key = source["full_key"];
	        this.app_folder_key = source["app_folder_key"];
	        this.keys_error = source["keys_error"];
	        this.redirect_url = source["redirect_url"];
	        this.scopes = source["scopes"];
	    }
	}

}

export namespace gdrive {
	
	export class DuplicateFolderGroup {
	    folder_name: string;
	    primary_folder_id: string;
	    // Go type: time
	    primary_created: any;
	    duplicate_ids: string[];
	    total_duplicates: number;
	    moved_items: number;
	
	    static createFrom(source: any = {}) {
	        return new DuplicateFolderGroup(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.folder_name = source["folder_name"];
	        this.primary_folder_id = source["primary_folder_id"];
	        this.primary_created = this.convertValues(source["primary_created"], null);
	        this.duplicate_ids = source["duplicate_ids"];
	        this.total_duplicates = source["total_duplicates"];
	        this.moved_items = source["moved_items"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DedupResult {
	    target_folder_id: string;
	    scanned_folders: number;
	    duplicate_groups: number;
	    merged_folders: number;
	    moved_items: number;
	    trashed_folders: number;
	    details: DuplicateFolderGroup[];
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new DedupResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.target_folder_id = source["target_folder_id"];
	        this.scanned_folders = source["scanned_folders"];
	        this.duplicate_groups = source["duplicate_groups"];
	        this.merged_folders = source["merged_folders"];
	        this.moved_items = source["moved_items"];
	        this.trashed_folders = source["trashed_folders"];
	        this.details = this.convertValues(source["details"], DuplicateFolderGroup);
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DriveItem {
	    id: string;
	    name: string;
	    mime_type: string;
	    modified_time: string;
	    size: number;
	    is_folder: boolean;
	    has_children: boolean;
	    shared_by?: string;
	    is_virtual?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new DriveItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.mime_type = source["mime_type"];
	        this.modified_time = source["modified_time"];
	        this.size = source["size"];
	        this.is_folder = source["is_folder"];
	        this.has_children = source["has_children"];
	        this.shared_by = source["shared_by"];
	        this.is_virtual = source["is_virtual"];
	    }
	}
	
	export class FolderTarget {
	    id: string;
	    relative_path: string;
	
	    static createFrom(source: any = {}) {
	        return new FolderTarget(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.relative_path = source["relative_path"];
	    }
	}
	export class GDriveAccountProfile {
	    id: string;
	    email: string;
	    display_name: string;
	    avatar_url: string;
	    storage_used: number;
	    storage_total: number;
	    is_default: boolean;
	    token_path: string;
	
	    static createFrom(source: any = {}) {
	        return new GDriveAccountProfile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.email = source["email"];
	        this.display_name = source["display_name"];
	        this.avatar_url = source["avatar_url"];
	        this.storage_used = source["storage_used"];
	        this.storage_total = source["storage_total"];
	        this.is_default = source["is_default"];
	        this.token_path = source["token_path"];
	    }
	}
	export class QuotaPreflightResult {
	    checked: boolean;
	    unlimited: boolean;
	    limit: number;
	    usage: number;
	    free: number;
	    required: number;
	    size_known: boolean;
	    storage_insufficient: boolean;
	    daily_used: number;
	    daily_limit: number;
	    daily_would_exceed: boolean;
	    shared_drive: boolean;
	    warn: boolean;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new QuotaPreflightResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.checked = source["checked"];
	        this.unlimited = source["unlimited"];
	        this.limit = source["limit"];
	        this.usage = source["usage"];
	        this.free = source["free"];
	        this.required = source["required"];
	        this.size_known = source["size_known"];
	        this.storage_insufficient = source["storage_insufficient"];
	        this.daily_used = source["daily_used"];
	        this.daily_limit = source["daily_limit"];
	        this.daily_would_exceed = source["daily_would_exceed"];
	        this.shared_drive = source["shared_drive"];
	        this.warn = source["warn"];
	        this.error = source["error"];
	    }
	}

}

export namespace gmail {
	
	export class GmailAttachmentConfig {
	    target_drive_folder_id: string;
	    target_drive_folder_name: string;
	    grouping_type: string;
	    allowed_extensions: string;
	    start_date: string;
	    end_date: string;
	    n_days_before: number;
	    email_filter: string;
	    process_label_name: string;
	    save_body_as_image: boolean;
	
	    static createFrom(source: any = {}) {
	        return new GmailAttachmentConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.target_drive_folder_id = source["target_drive_folder_id"];
	        this.target_drive_folder_name = source["target_drive_folder_name"];
	        this.grouping_type = source["grouping_type"];
	        this.allowed_extensions = source["allowed_extensions"];
	        this.start_date = source["start_date"];
	        this.end_date = source["end_date"];
	        this.n_days_before = source["n_days_before"];
	        this.email_filter = source["email_filter"];
	        this.process_label_name = source["process_label_name"];
	        this.save_body_as_image = source["save_body_as_image"];
	    }
	}

}

export namespace main {
	
	export class LocalItem {
	    name: string;
	    path: string;
	    is_dir: boolean;
	    size: number;
	    mod_time: string;
	
	    static createFrom(source: any = {}) {
	        return new LocalItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.is_dir = source["is_dir"];
	        this.size = source["size"];
	        this.mod_time = source["mod_time"];
	    }
	}
	export class NCTunnelCapabilities {
	    cloudflared_installed: boolean;
	    cloudflared_managed: boolean;
	    cloudflared_path?: string;
	    ssh_tunnel_available: boolean;
	    tailscale_installed: boolean;
	    tailscale_managed: boolean;
	    tailscale_path?: string;
	    tailscale_version?: string;
	    tailscale_backend_state?: string;
	    tailscale_logged_in: boolean;
	    tailscale_ip?: string;
	    tailscale_dns_name?: string;
	    tailscale_funnel_url?: string;
	    tailscale_funnel_ready: boolean;
	    tailscale_funnel_reason?: string;
	    tailscale_via_service: boolean;
	    tailscale_service_state?: string;
	
	    static createFrom(source: any = {}) {
	        return new NCTunnelCapabilities(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.cloudflared_installed = source["cloudflared_installed"];
	        this.cloudflared_managed = source["cloudflared_managed"];
	        this.cloudflared_path = source["cloudflared_path"];
	        this.ssh_tunnel_available = source["ssh_tunnel_available"];
	        this.tailscale_installed = source["tailscale_installed"];
	        this.tailscale_managed = source["tailscale_managed"];
	        this.tailscale_path = source["tailscale_path"];
	        this.tailscale_version = source["tailscale_version"];
	        this.tailscale_backend_state = source["tailscale_backend_state"];
	        this.tailscale_logged_in = source["tailscale_logged_in"];
	        this.tailscale_ip = source["tailscale_ip"];
	        this.tailscale_dns_name = source["tailscale_dns_name"];
	        this.tailscale_funnel_url = source["tailscale_funnel_url"];
	        this.tailscale_funnel_ready = source["tailscale_funnel_ready"];
	        this.tailscale_funnel_reason = source["tailscale_funnel_reason"];
	        this.tailscale_via_service = source["tailscale_via_service"];
	        this.tailscale_service_state = source["tailscale_service_state"];
	    }
	}
	export class SetupStatus {
	    has_credentials: boolean;
	    has_accounts: boolean;
	    default_lang: string;
	    app_version: string;
	    base_dir: string;
	    migration_status: string;
	    migration_source: string;
	    migration_error: string;
	
	    static createFrom(source: any = {}) {
	        return new SetupStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.has_credentials = source["has_credentials"];
	        this.has_accounts = source["has_accounts"];
	        this.default_lang = source["default_lang"];
	        this.app_version = source["app_version"];
	        this.base_dir = source["base_dir"];
	        this.migration_status = source["migration_status"];
	        this.migration_source = source["migration_source"];
	        this.migration_error = source["migration_error"];
	    }
	}

}

export namespace ncommander {
	
	export class ArchiveFileItem {
	    name: string;
	    size: number;
	    size_display: string;
	    is_dir: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ArchiveFileItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.size = source["size"];
	        this.size_display = source["size_display"];
	        this.is_dir = source["is_dir"];
	    }
	}
	export class CloudRelayPrecheckResult {
	    eligible: boolean;
	    enabled: boolean;
	    available: boolean;
	    provider?: string;
	    version?: string;
	    latency_ms?: number;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new CloudRelayPrecheckResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.eligible = source["eligible"];
	        this.enabled = source["enabled"];
	        this.available = source["available"];
	        this.provider = source["provider"];
	        this.version = source["version"];
	        this.latency_ms = source["latency_ms"];
	        this.error = source["error"];
	    }
	}
	export class DeduplicateFilesResult {
	    total_scanned_count: number;
	    deleted_files_count: number;
	    renamed_files_count: number;
	    skipped_files_count: number;
	    deleted_files: string[];
	    errors: string[];
	
	    static createFrom(source: any = {}) {
	        return new DeduplicateFilesResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.total_scanned_count = source["total_scanned_count"];
	        this.deleted_files_count = source["deleted_files_count"];
	        this.renamed_files_count = source["renamed_files_count"];
	        this.skipped_files_count = source["skipped_files_count"];
	        this.deleted_files = source["deleted_files"];
	        this.errors = source["errors"];
	    }
	}
	export class DeleteItemSummary {
	    path: string;
	    name: string;
	    isDir: boolean;
	    isSymlink?: boolean;
	    files: number;
	    dirs: number;
	    bytes: number;
	    nonEmpty: boolean;
	
	    static createFrom(source: any = {}) {
	        return new DeleteItemSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.name = source["name"];
	        this.isDir = source["isDir"];
	        this.isSymlink = source["isSymlink"];
	        this.files = source["files"];
	        this.dirs = source["dirs"];
	        this.bytes = source["bytes"];
	        this.nonEmpty = source["nonEmpty"];
	    }
	}
	export class DeleteSummary {
	    items: DeleteItemSummary[];
	    totalFiles: number;
	    totalDirs: number;
	    totalBytes: number;
	    truncated: boolean;
	    hasNonEmpty: boolean;
	
	    static createFrom(source: any = {}) {
	        return new DeleteSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.items = this.convertValues(source["items"], DeleteItemSummary);
	        this.totalFiles = source["totalFiles"];
	        this.totalDirs = source["totalDirs"];
	        this.totalBytes = source["totalBytes"];
	        this.truncated = source["truncated"];
	        this.hasNonEmpty = source["hasNonEmpty"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DiffCompareRequest {
	    left_kind: string;
	    left_path: string;
	    right_kind: string;
	    right_path: string;
	    content_verify: boolean;
	
	    static createFrom(source: any = {}) {
	        return new DiffCompareRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.left_kind = source["left_kind"];
	        this.left_path = source["left_path"];
	        this.right_kind = source["right_kind"];
	        this.right_path = source["right_path"];
	        this.content_verify = source["content_verify"];
	    }
	}
	export class DiffMeta {
	    full_path: string;
	    is_dir: boolean;
	    size: number;
	    // Go type: time
	    mtime?: any;
	    md5: string;
	    drive_id: string;
	    mime_type: string;
	
	    static createFrom(source: any = {}) {
	        return new DiffMeta(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.full_path = source["full_path"];
	        this.is_dir = source["is_dir"];
	        this.size = source["size"];
	        this.mtime = this.convertValues(source["mtime"], null);
	        this.md5 = source["md5"];
	        this.drive_id = source["drive_id"];
	        this.mime_type = source["mime_type"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DiffItem {
	    rel_path: string;
	    name: string;
	    is_dir: boolean;
	    status: string;
	    newer_side: string;
	    left?: DiffMeta;
	    right?: DiffMeta;
	    subtree_files: number;
	    subtree_dirs: number;
	    subtree_bytes: number;
	    locked_by?: string;
	
	    static createFrom(source: any = {}) {
	        return new DiffItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.rel_path = source["rel_path"];
	        this.name = source["name"];
	        this.is_dir = source["is_dir"];
	        this.status = source["status"];
	        this.newer_side = source["newer_side"];
	        this.left = this.convertValues(source["left"], DiffMeta);
	        this.right = this.convertValues(source["right"], DiffMeta);
	        this.subtree_files = source["subtree_files"];
	        this.subtree_dirs = source["subtree_dirs"];
	        this.subtree_bytes = source["subtree_bytes"];
	        this.locked_by = source["locked_by"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DiffItemsPage {
	    items: DiffItem[];
	    total: number;
	    offset: number;
	
	    static createFrom(source: any = {}) {
	        return new DiffItemsPage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.items = this.convertValues(source["items"], DiffItem);
	        this.total = source["total"];
	        this.offset = source["offset"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DiffRoot {
	    source_kind: string;
	    root_path: string;
	    display: string;
	
	    static createFrom(source: any = {}) {
	        return new DiffRoot(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.source_kind = source["source_kind"];
	        this.root_path = source["root_path"];
	        this.display = source["display"];
	    }
	}
	export class DiffJobPreview {
	    items: DiffItem[];
	    total_items: number;
	    files: number;
	    dirs: number;
	    bytes: number;
	    same_files_untouched: number;
	    excluded_blocked: number;
	    excluded_locked: number;
	    source: DiffRoot;
	    target: DiffRoot;
	    permanent_delete: boolean;
	    scope_counts?: Record<string, number>;
	
	    static createFrom(source: any = {}) {
	        return new DiffJobPreview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.items = this.convertValues(source["items"], DiffItem);
	        this.total_items = source["total_items"];
	        this.files = source["files"];
	        this.dirs = source["dirs"];
	        this.bytes = source["bytes"];
	        this.same_files_untouched = source["same_files_untouched"];
	        this.excluded_blocked = source["excluded_blocked"];
	        this.excluded_locked = source["excluded_locked"];
	        this.source = this.convertValues(source["source"], DiffRoot);
	        this.target = this.convertValues(source["target"], DiffRoot);
	        this.permanent_delete = source["permanent_delete"];
	        this.scope_counts = source["scope_counts"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class DiffJobRequest {
	    diff_id: string;
	    op: string;
	    side: string;
	    categories: string[];
	    scope_paths: string[];
	    worker_count: number;
	    max_speed_mbps: number;
	    force_local?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new DiffJobRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.diff_id = source["diff_id"];
	        this.op = source["op"];
	        this.side = source["side"];
	        this.categories = source["categories"];
	        this.scope_paths = source["scope_paths"];
	        this.worker_count = source["worker_count"];
	        this.max_speed_mbps = source["max_speed_mbps"];
	        this.force_local = source["force_local"];
	    }
	}
	export class DiffJobStartResult {
	    job_ids: string[];
	    error: string;
	
	    static createFrom(source: any = {}) {
	        return new DiffJobStartResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.job_ids = source["job_ids"];
	        this.error = source["error"];
	    }
	}
	
	
	export class ScanError {
	    side: string;
	    rel_path: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new ScanError(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.side = source["side"];
	        this.rel_path = source["rel_path"];
	        this.message = source["message"];
	    }
	}
	export class DiffSummary {
	    counts: Record<string, number>;
	    bytes: Record<string, number>;
	    same_files: number;
	    same_dirs: number;
	    modified_newer_left: number;
	    modified_newer_right: number;
	    skipped: number;
	    unreadable_dirs: number;
	
	    static createFrom(source: any = {}) {
	        return new DiffSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.counts = source["counts"];
	        this.bytes = source["bytes"];
	        this.same_files = source["same_files"];
	        this.same_dirs = source["same_dirs"];
	        this.modified_newer_left = source["modified_newer_left"];
	        this.modified_newer_right = source["modified_newer_right"];
	        this.skipped = source["skipped"];
	        this.unreadable_dirs = source["unreadable_dirs"];
	    }
	}
	export class DiffSetView {
	    id: string;
	    // Go type: time
	    created_at: any;
	    left: DiffRoot;
	    right: DiffRoot;
	    profile_name: string;
	    state: string;
	    summary: DiffSummary;
	    scan_errors: ScanError[];
	
	    static createFrom(source: any = {}) {
	        return new DiffSetView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.left = this.convertValues(source["left"], DiffRoot);
	        this.right = this.convertValues(source["right"], DiffRoot);
	        this.profile_name = source["profile_name"];
	        this.state = source["state"];
	        this.summary = this.convertValues(source["summary"], DiffSummary);
	        this.scan_errors = this.convertValues(source["scan_errors"], ScanError);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class FileEntry {
	    name: string;
	    full_path: string;
	    is_dir: boolean;
	    is_symlink?: boolean;
	    size: number;
	    size_display: string;
	    type_label: string;
	    // Go type: time
	    modified_utc?: any;
	    mod_time_str: string;
	    extension: string;
	    drive_id?: string;
	    mime_type?: string;
	    md5_checksum?: string;
	    content_hash?: string;
	    shared_by?: string;
	    is_virtual?: boolean;
	    is_shared?: boolean;
	    share_id?: string;
	    share_active_count?: number;
	    weblink_shared?: boolean;
	    weblink_share_id?: string;
	    weblink_count?: number;
	
	    static createFrom(source: any = {}) {
	        return new FileEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.full_path = source["full_path"];
	        this.is_dir = source["is_dir"];
	        this.is_symlink = source["is_symlink"];
	        this.size = source["size"];
	        this.size_display = source["size_display"];
	        this.type_label = source["type_label"];
	        this.modified_utc = this.convertValues(source["modified_utc"], null);
	        this.mod_time_str = source["mod_time_str"];
	        this.extension = source["extension"];
	        this.drive_id = source["drive_id"];
	        this.mime_type = source["mime_type"];
	        this.md5_checksum = source["md5_checksum"];
	        this.content_hash = source["content_hash"];
	        this.shared_by = source["shared_by"];
	        this.is_virtual = source["is_virtual"];
	        this.is_shared = source["is_shared"];
	        this.share_id = source["share_id"];
	        this.share_active_count = source["share_active_count"];
	        this.weblink_shared = source["weblink_shared"];
	        this.weblink_share_id = source["weblink_share_id"];
	        this.weblink_count = source["weblink_count"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class FilePreview {
	    type: string;
	    content: string;
	    mime_type: string;
	    size: number;
	    name: string;
	    info: string;
	
	    static createFrom(source: any = {}) {
	        return new FilePreview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.content = source["content"];
	        this.mime_type = source["mime_type"];
	        this.size = source["size"];
	        this.name = source["name"];
	        this.info = source["info"];
	    }
	}
	export class GDriveLinkPreview {
	    item_id: string;
	    resource_key?: string;
	    name: string;
	    mime_type: string;
	    is_folder: boolean;
	    size: number;
	    owner_email?: string;
	    can_edit: boolean;
	    can_delete: boolean;
	    permission: string;
	    account_id?: string;
	    account_email?: string;
	
	    static createFrom(source: any = {}) {
	        return new GDriveLinkPreview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.item_id = source["item_id"];
	        this.resource_key = source["resource_key"];
	        this.name = source["name"];
	        this.mime_type = source["mime_type"];
	        this.is_folder = source["is_folder"];
	        this.size = source["size"];
	        this.owner_email = source["owner_email"];
	        this.can_edit = source["can_edit"];
	        this.can_delete = source["can_delete"];
	        this.permission = source["permission"];
	        this.account_id = source["account_id"];
	        this.account_email = source["account_email"];
	    }
	}
	export class ItemProperties {
	    name: string;
	    full_path: string;
	    is_dir: boolean;
	    size: number;
	    size_display: string;
	    size_on_disk: number;
	    size_on_disk_display: string;
	    type_label: string;
	    mime_type?: string;
	    extension?: string;
	    location: string;
	    created_time_str?: string;
	    modified_time_str?: string;
	    accessed_time_str?: string;
	    file_count: number;
	    folder_count: number;
	    md5_checksum?: string;
	    sha256_checksum?: string;
	    drive_id?: string;
	    web_view_link?: string;
	    owner_email?: string;
	    version?: number;
	    permissions?: string;
	    attributes?: string;
	    is_symlink?: boolean;
	    symlink_target?: string;
	    image_dimensions?: string;
	    media_duration?: string;
	    media_resolution?: string;
	    media_bitrate?: string;
	    media_sample_rate?: string;
	    media_channels?: string;
	    audio_title?: string;
	    audio_artist?: string;
	    audio_album?: string;
	    audio_year?: string;
	    audio_genre?: string;
	    archive_file_count?: number;
	    archive_folder_count?: number;
	    archive_uncompressed_size?: number;
	    archive_uncompressed_size_display?: string;
	    archive_ratio?: string;
	    archive_sample_files?: ArchiveFileItem[];
	    archive_has_more_files?: boolean;
	    archive_more_files_count?: number;
	    archive_partial?: boolean;
	    doc_page_count?: number;
	    doc_word_count?: number;
	    doc_sheet_count?: number;
	    doc_sheet_names?: string;
	    doc_slide_count?: number;
	    doc_summary_text?: string;
	    doc_author?: string;
	    doc_title?: string;
	    is_multi_select: boolean;
	    total_selected_files: number;
	    total_selected_folders: number;
	    source_kind: string;
	
	    static createFrom(source: any = {}) {
	        return new ItemProperties(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.full_path = source["full_path"];
	        this.is_dir = source["is_dir"];
	        this.size = source["size"];
	        this.size_display = source["size_display"];
	        this.size_on_disk = source["size_on_disk"];
	        this.size_on_disk_display = source["size_on_disk_display"];
	        this.type_label = source["type_label"];
	        this.mime_type = source["mime_type"];
	        this.extension = source["extension"];
	        this.location = source["location"];
	        this.created_time_str = source["created_time_str"];
	        this.modified_time_str = source["modified_time_str"];
	        this.accessed_time_str = source["accessed_time_str"];
	        this.file_count = source["file_count"];
	        this.folder_count = source["folder_count"];
	        this.md5_checksum = source["md5_checksum"];
	        this.sha256_checksum = source["sha256_checksum"];
	        this.drive_id = source["drive_id"];
	        this.web_view_link = source["web_view_link"];
	        this.owner_email = source["owner_email"];
	        this.version = source["version"];
	        this.permissions = source["permissions"];
	        this.attributes = source["attributes"];
	        this.is_symlink = source["is_symlink"];
	        this.symlink_target = source["symlink_target"];
	        this.image_dimensions = source["image_dimensions"];
	        this.media_duration = source["media_duration"];
	        this.media_resolution = source["media_resolution"];
	        this.media_bitrate = source["media_bitrate"];
	        this.media_sample_rate = source["media_sample_rate"];
	        this.media_channels = source["media_channels"];
	        this.audio_title = source["audio_title"];
	        this.audio_artist = source["audio_artist"];
	        this.audio_album = source["audio_album"];
	        this.audio_year = source["audio_year"];
	        this.audio_genre = source["audio_genre"];
	        this.archive_file_count = source["archive_file_count"];
	        this.archive_folder_count = source["archive_folder_count"];
	        this.archive_uncompressed_size = source["archive_uncompressed_size"];
	        this.archive_uncompressed_size_display = source["archive_uncompressed_size_display"];
	        this.archive_ratio = source["archive_ratio"];
	        this.archive_sample_files = this.convertValues(source["archive_sample_files"], ArchiveFileItem);
	        this.archive_has_more_files = source["archive_has_more_files"];
	        this.archive_more_files_count = source["archive_more_files_count"];
	        this.archive_partial = source["archive_partial"];
	        this.doc_page_count = source["doc_page_count"];
	        this.doc_word_count = source["doc_word_count"];
	        this.doc_sheet_count = source["doc_sheet_count"];
	        this.doc_sheet_names = source["doc_sheet_names"];
	        this.doc_slide_count = source["doc_slide_count"];
	        this.doc_summary_text = source["doc_summary_text"];
	        this.doc_author = source["doc_author"];
	        this.doc_title = source["doc_title"];
	        this.is_multi_select = source["is_multi_select"];
	        this.total_selected_files = source["total_selected_files"];
	        this.total_selected_folders = source["total_selected_folders"];
	        this.source_kind = source["source_kind"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class KnownHostInfo {
	    protocol: string;
	    host_port: string;
	    algorithm: string;
	    fingerprint: string;
	    first_seen: string;
	
	    static createFrom(source: any = {}) {
	        return new KnownHostInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.protocol = source["protocol"];
	        this.host_port = source["host_port"];
	        this.algorithm = source["algorithm"];
	        this.fingerprint = source["fingerprint"];
	        this.first_seen = source["first_seen"];
	    }
	}
	export class MergeFoldersResult {
	    merged_folders_count: number;
	    moved_files_count: number;
	    skipped_files_count: number;
	    renamed_files_count: number;
	    deleted_folders: string[];
	    master_folder_path: string;
	    errors: string[];
	
	    static createFrom(source: any = {}) {
	        return new MergeFoldersResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.merged_folders_count = source["merged_folders_count"];
	        this.moved_files_count = source["moved_files_count"];
	        this.skipped_files_count = source["skipped_files_count"];
	        this.renamed_files_count = source["renamed_files_count"];
	        this.deleted_folders = source["deleted_folders"];
	        this.master_folder_path = source["master_folder_path"];
	        this.errors = source["errors"];
	    }
	}
	export class NCMagnetPreview {
	    share_id: string;
	    name: string;
	    host_name: string;
	    permission: string;
	    endpoints: string[];
	    requires_pin: boolean;
	    is_expired: boolean;
	    expires_at?: number;
	    alias?: string;
	
	    static createFrom(source: any = {}) {
	        return new NCMagnetPreview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.share_id = source["share_id"];
	        this.name = source["name"];
	        this.host_name = source["host_name"];
	        this.permission = source["permission"];
	        this.endpoints = source["endpoints"];
	        this.requires_pin = source["requires_pin"];
	        this.is_expired = source["is_expired"];
	        this.expires_at = source["expires_at"];
	        this.alias = source["alias"];
	    }
	}
	export class NCShareActivityLog {
	    event_id: string;
	    share_id: string;
	    client_id: string;
	    client_name: string;
	    remote_ip: string;
	    action: string;
	    path: string;
	    size?: number;
	    bytes_xfer?: number;
	    speed_mbs?: number;
	    status: string;
	    error_msg?: string;
	    // Go type: time
	    timestamp: any;
	
	    static createFrom(source: any = {}) {
	        return new NCShareActivityLog(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.event_id = source["event_id"];
	        this.share_id = source["share_id"];
	        this.client_id = source["client_id"];
	        this.client_name = source["client_name"];
	        this.remote_ip = source["remote_ip"];
	        this.action = source["action"];
	        this.path = source["path"];
	        this.size = source["size"];
	        this.bytes_xfer = source["bytes_xfer"];
	        this.speed_mbs = source["speed_mbs"];
	        this.status = source["status"];
	        this.error_msg = source["error_msg"];
	        this.timestamp = this.convertValues(source["timestamp"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class NCShareCreateRequest {
	    local_path: string;
	    name?: string;
	    host_name?: string;
	    share_kind?: string;
	    permission: string;
	    enable_tunnel: boolean;
	    pin?: string;
	    persistent: boolean;
	    expires_in_min?: number;
	    max_downloads?: number;
	    max_upload_mb?: number;
	
	    static createFrom(source: any = {}) {
	        return new NCShareCreateRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.local_path = source["local_path"];
	        this.name = source["name"];
	        this.host_name = source["host_name"];
	        this.share_kind = source["share_kind"];
	        this.permission = source["permission"];
	        this.enable_tunnel = source["enable_tunnel"];
	        this.pin = source["pin"];
	        this.persistent = source["persistent"];
	        this.expires_in_min = source["expires_in_min"];
	        this.max_downloads = source["max_downloads"];
	        this.max_upload_mb = source["max_upload_mb"];
	    }
	}
	export class NCShareSession {
	    session_id: string;
	    client_id: string;
	    client_name: string;
	    remote_ip: string;
	    // Go type: time
	    connected_at: any;
	    // Go type: time
	    last_seen: any;
	    current_path: string;
	    active_transfer?: string;
	    transfer_bytes?: number;
	    transfer_total?: number;
	    transfer_percent?: number;
	    transfer_speed?: number;
	    revoked: boolean;
	
	    static createFrom(source: any = {}) {
	        return new NCShareSession(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.session_id = source["session_id"];
	        this.client_id = source["client_id"];
	        this.client_name = source["client_name"];
	        this.remote_ip = source["remote_ip"];
	        this.connected_at = this.convertValues(source["connected_at"], null);
	        this.last_seen = this.convertValues(source["last_seen"], null);
	        this.current_path = source["current_path"];
	        this.active_transfer = source["active_transfer"];
	        this.transfer_bytes = source["transfer_bytes"];
	        this.transfer_total = source["transfer_total"];
	        this.transfer_percent = source["transfer_percent"];
	        this.transfer_speed = source["transfer_speed"];
	        this.revoked = source["revoked"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class NCWebLinkDownloadEvent {
	    // Go type: time
	    timestamp: any;
	    remote_ip: string;
	    path: string;
	    size?: number;
	    user_agent?: string;
	    same_session?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new NCWebLinkDownloadEvent(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.timestamp = this.convertValues(source["timestamp"], null);
	        this.remote_ip = source["remote_ip"];
	        this.path = source["path"];
	        this.size = source["size"];
	        this.user_agent = source["user_agent"];
	        this.same_session = source["same_session"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class NCShareInfo {
	    share_id: string;
	    local_path: string;
	    name: string;
	    host_name?: string;
	    share_kind?: string;
	    is_file?: boolean;
	    magnet_uri: string;
	    web_url?: string;
	    permission: string;
	    active_guests: number;
	    tunnel_active: boolean;
	    tunnel_url?: string;
	    direct_url?: string;
	    persistent: boolean;
	    has_pin: boolean;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    expires_at?: any;
	    // Go type: time
	    active_pass_until?: any;
	    max_downloads?: number;
	    download_count?: number;
	    downloads?: NCWebLinkDownloadEvent[];
	    max_upload_mb?: number;
	
	    static createFrom(source: any = {}) {
	        return new NCShareInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.share_id = source["share_id"];
	        this.local_path = source["local_path"];
	        this.name = source["name"];
	        this.host_name = source["host_name"];
	        this.share_kind = source["share_kind"];
	        this.is_file = source["is_file"];
	        this.magnet_uri = source["magnet_uri"];
	        this.web_url = source["web_url"];
	        this.permission = source["permission"];
	        this.active_guests = source["active_guests"];
	        this.tunnel_active = source["tunnel_active"];
	        this.tunnel_url = source["tunnel_url"];
	        this.direct_url = source["direct_url"];
	        this.persistent = source["persistent"];
	        this.has_pin = source["has_pin"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.expires_at = this.convertValues(source["expires_at"], null);
	        this.active_pass_until = this.convertValues(source["active_pass_until"], null);
	        this.max_downloads = source["max_downloads"];
	        this.download_count = source["download_count"];
	        this.downloads = this.convertValues(source["downloads"], NCWebLinkDownloadEvent);
	        this.max_upload_mb = source["max_upload_mb"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class NCShareDetailedStatus {
	    share_info: NCShareInfo;
	    sessions: NCShareSession[];
	    recent_events: NCShareActivityLog[];
	
	    static createFrom(source: any = {}) {
	        return new NCShareDetailedStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.share_info = this.convertValues(source["share_info"], NCShareInfo);
	        this.sessions = this.convertValues(source["sessions"], NCShareSession);
	        this.recent_events = this.convertValues(source["recent_events"], NCShareActivityLog);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	
	export class NCShareUpdateRequest {
	    permission?: string;
	    pin?: string;
	    has_pin?: boolean;
	    enable_tunnel?: boolean;
	    persistent?: boolean;
	    max_upload_mb?: number;
	    max_downloads?: number;
	    expires_in_min?: number;
	
	    static createFrom(source: any = {}) {
	        return new NCShareUpdateRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.permission = source["permission"];
	        this.pin = source["pin"];
	        this.has_pin = source["has_pin"];
	        this.enable_tunnel = source["enable_tunnel"];
	        this.persistent = source["persistent"];
	        this.max_upload_mb = source["max_upload_mb"];
	        this.max_downloads = source["max_downloads"];
	        this.expires_in_min = source["expires_in_min"];
	    }
	}
	export class NCWebLinkArchiveEntry {
	    share_id: string;
	    token: string;
	    local_path: string;
	    name: string;
	    is_file?: boolean;
	    web_url?: string;
	    use_tunnel: boolean;
	    pin_hash?: string;
	    pin_salt?: string;
	    pin_required?: boolean;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    expires_at?: any;
	    // Go type: time
	    archived_at: any;
	    archive_reason: string;
	    max_downloads?: number;
	    download_count?: number;
	    downloads?: NCWebLinkDownloadEvent[];
	
	    static createFrom(source: any = {}) {
	        return new NCWebLinkArchiveEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.share_id = source["share_id"];
	        this.token = source["token"];
	        this.local_path = source["local_path"];
	        this.name = source["name"];
	        this.is_file = source["is_file"];
	        this.web_url = source["web_url"];
	        this.use_tunnel = source["use_tunnel"];
	        this.pin_hash = source["pin_hash"];
	        this.pin_salt = source["pin_salt"];
	        this.pin_required = source["pin_required"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.expires_at = this.convertValues(source["expires_at"], null);
	        this.archived_at = this.convertValues(source["archived_at"], null);
	        this.archive_reason = source["archive_reason"];
	        this.max_downloads = source["max_downloads"];
	        this.download_count = source["download_count"];
	        this.downloads = this.convertValues(source["downloads"], NCWebLinkDownloadEvent);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class NCWebLinkDashboard {
	    live: NCShareInfo[];
	    archive: NCWebLinkArchiveEntry[];
	
	    static createFrom(source: any = {}) {
	        return new NCWebLinkDashboard(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.live = this.convertValues(source["live"], NCShareInfo);
	        this.archive = this.convertValues(source["archive"], NCWebLinkArchiveEntry);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class NCWebLinkExtendRequest {
	    add_minutes?: number;
	    set_unlimited_expiry?: boolean;
	    add_downloads?: number;
	    set_unlimited_downloads?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new NCWebLinkExtendRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.add_minutes = source["add_minutes"];
	        this.set_unlimited_expiry = source["set_unlimited_expiry"];
	        this.add_downloads = source["add_downloads"];
	        this.set_unlimited_downloads = source["set_unlimited_downloads"];
	    }
	}
	export class QueueItemRecord {
	    id: number;
	    job_id: string;
	    src_path: string;
	    tgt_dir: string;
	    size: number;
	    status: string;
	    error_msg: string;
	
	    static createFrom(source: any = {}) {
	        return new QueueItemRecord(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.job_id = source["job_id"];
	        this.src_path = source["src_path"];
	        this.tgt_dir = source["tgt_dir"];
	        this.size = source["size"];
	        this.status = source["status"];
	        this.error_msg = source["error_msg"];
	    }
	}
	export class QueuePreviewItem {
	    name: string;
	    path: string;
	    is_dir: boolean;
	    size: number;
	    size_display: string;
	
	    static createFrom(source: any = {}) {
	        return new QueuePreviewItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.path = source["path"];
	        this.is_dir = source["is_dir"];
	        this.size = source["size"];
	        this.size_display = source["size_display"];
	    }
	}
	export class QueuePreviewResult {
	    job_id: string;
	    items: QueuePreviewItem[];
	    total_count: number;
	    has_more: boolean;
	    truncated_count: number;
	    truncated_text: string;
	
	    static createFrom(source: any = {}) {
	        return new QueuePreviewResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.job_id = source["job_id"];
	        this.items = this.convertValues(source["items"], QueuePreviewItem);
	        this.total_count = source["total_count"];
	        this.has_more = source["has_more"];
	        this.truncated_count = source["truncated_count"];
	        this.truncated_text = source["truncated_text"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class SearchAlias {
	    name: string;
	    patterns: string[];
	
	    static createFrom(source: any = {}) {
	        return new SearchAlias(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.patterns = source["patterns"];
	    }
	}
	export class SearchHashPreview {
	    candidates: number;
	    groups: number;
	    local_bytes: number;
	    download_bytes: number;
	    download_by_kind: Record<string, number>;
	    unhashable: number;
	
	    static createFrom(source: any = {}) {
	        return new SearchHashPreview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.candidates = source["candidates"];
	        this.groups = source["groups"];
	        this.local_bytes = source["local_bytes"];
	        this.download_bytes = source["download_bytes"];
	        this.download_by_kind = source["download_by_kind"];
	        this.unhashable = source["unhashable"];
	    }
	}
	export class SearchItem {
	    id: number;
	    name: string;
	    full_path: string;
	    rel_path: string;
	    is_dir: boolean;
	    size: number;
	    // Go type: time
	    mtime?: any;
	    ext: string;
	    drive_id: string;
	    mime_type: string;
	    md5: string;
	    hash_state: string;
	    group_id: number;
	    op_state: string;
	
	    static createFrom(source: any = {}) {
	        return new SearchItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.full_path = source["full_path"];
	        this.rel_path = source["rel_path"];
	        this.is_dir = source["is_dir"];
	        this.size = source["size"];
	        this.mtime = this.convertValues(source["mtime"], null);
	        this.ext = source["ext"];
	        this.drive_id = source["drive_id"];
	        this.mime_type = source["mime_type"];
	        this.md5 = source["md5"];
	        this.hash_state = source["hash_state"];
	        this.group_id = source["group_id"];
	        this.op_state = source["op_state"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SearchJobPreview {
	    items: SearchItem[];
	    files: number;
	    dirs: number;
	    bytes: number;
	    renamed: number;
	    skipped_self: number;
	    excluded_ambiguous: number;
	    excluded_done: number;
	    running_search: boolean;
	    target: DiffRoot;
	    permanent_delete: boolean;
	    ids: number[];
	
	    static createFrom(source: any = {}) {
	        return new SearchJobPreview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.items = this.convertValues(source["items"], SearchItem);
	        this.files = source["files"];
	        this.dirs = source["dirs"];
	        this.bytes = source["bytes"];
	        this.renamed = source["renamed"];
	        this.skipped_self = source["skipped_self"];
	        this.excluded_ambiguous = source["excluded_ambiguous"];
	        this.excluded_done = source["excluded_done"];
	        this.running_search = source["running_search"];
	        this.target = this.convertValues(source["target"], DiffRoot);
	        this.permanent_delete = source["permanent_delete"];
	        this.ids = source["ids"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SearchView {
	    sort_col: string;
	    sort_desc: boolean;
	    col_filters: Record<string, string>;
	    group_id: number;
	    only_selected_ids: number[];
	
	    static createFrom(source: any = {}) {
	        return new SearchView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.sort_col = source["sort_col"];
	        this.sort_desc = source["sort_desc"];
	        this.col_filters = source["col_filters"];
	        this.group_id = source["group_id"];
	        this.only_selected_ids = source["only_selected_ids"];
	    }
	}
	export class SearchJobRequest {
	    search_id: string;
	    op: string;
	    ids: number[];
	    view?: SearchView;
	    layout: string;
	    conflict: string;
	    target_kind: string;
	    target_path: string;
	    target_drive_folder_id: string;
	    worker_count: number;
	    max_speed_mbps: number;
	    force_local?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SearchJobRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.search_id = source["search_id"];
	        this.op = source["op"];
	        this.ids = source["ids"];
	        this.view = this.convertValues(source["view"], SearchView);
	        this.layout = source["layout"];
	        this.conflict = source["conflict"];
	        this.target_kind = source["target_kind"];
	        this.target_path = source["target_path"];
	        this.target_drive_folder_id = source["target_drive_folder_id"];
	        this.worker_count = source["worker_count"];
	        this.max_speed_mbps = source["max_speed_mbps"];
	        this.force_local = source["force_local"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SearchPage {
	    rows: SearchItem[];
	    total_visible: number;
	    total_all: number;
	    visible_bytes: number;
	    bad_filters: string[];
	
	    static createFrom(source: any = {}) {
	        return new SearchPage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.rows = this.convertValues(source["rows"], SearchItem);
	        this.total_visible = source["total_visible"];
	        this.total_all = source["total_all"];
	        this.visible_bytes = source["visible_bytes"];
	        this.bad_filters = source["bad_filters"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SearchRequest {
	    source_kind: string;
	    root_path: string;
	    drive_folder_id: string;
	    query: string;
	    aliases: SearchAlias[];
	    include_dirs: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SearchRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.source_kind = source["source_kind"];
	        this.root_path = source["root_path"];
	        this.drive_folder_id = source["drive_folder_id"];
	        this.query = source["query"];
	        this.aliases = this.convertValues(source["aliases"], SearchAlias);
	        this.include_dirs = source["include_dirs"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SearchSetView {
	    id: string;
	    // Go type: time
	    created_at: any;
	    root: DiffRoot;
	    query: string;
	    include_dirs: boolean;
	    state: string;
	    error: string;
	    dirs: number;
	    files: number;
	    matched: number;
	    failed_dirs: ScanError[];
	    total_bytes: number;
	    version: number;
	
	    static createFrom(source: any = {}) {
	        return new SearchSetView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.root = this.convertValues(source["root"], DiffRoot);
	        this.query = source["query"];
	        this.include_dirs = source["include_dirs"];
	        this.state = source["state"];
	        this.error = source["error"];
	        this.dirs = source["dirs"];
	        this.files = source["files"];
	        this.matched = source["matched"];
	        this.failed_dirs = this.convertValues(source["failed_dirs"], ScanError);
	        this.total_bytes = source["total_bytes"];
	        this.version = source["version"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class ShareAddRequest {
	    emails: string[];
	    role: string;
	    notify: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new ShareAddRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.emails = source["emails"];
	        this.role = source["role"];
	        this.notify = source["notify"];
	        this.message = source["message"];
	    }
	}
	export class ShareGeneralAccess {
	    type: string;
	    role?: string;
	    domain?: string;
	    permission_id?: string;
	    discoverable: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ShareGeneralAccess(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.role = source["role"];
	        this.domain = source["domain"];
	        this.permission_id = source["permission_id"];
	        this.discoverable = source["discoverable"];
	    }
	}
	export class SharePermission {
	    id: string;
	    type: string;
	    role: string;
	    email?: string;
	    display_name?: string;
	    domain?: string;
	    is_owner: boolean;
	    is_me: boolean;
	    inherited: boolean;
	    editable: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SharePermission(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.type = source["type"];
	        this.role = source["role"];
	        this.email = source["email"];
	        this.display_name = source["display_name"];
	        this.domain = source["domain"];
	        this.is_owner = source["is_owner"];
	        this.is_me = source["is_me"];
	        this.inherited = source["inherited"];
	        this.editable = source["editable"];
	    }
	}
	export class ShareInfo {
	    drive_id: string;
	    name: string;
	    is_dir: boolean;
	    mime_type: string;
	    web_view_link: string;
	    can_share: boolean;
	    is_shared_drive_item: boolean;
	    account_domain?: string;
	    account_is_workspace: boolean;
	    general_access: ShareGeneralAccess;
	    permissions: SharePermission[];
	
	    static createFrom(source: any = {}) {
	        return new ShareInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.drive_id = source["drive_id"];
	        this.name = source["name"];
	        this.is_dir = source["is_dir"];
	        this.mime_type = source["mime_type"];
	        this.web_view_link = source["web_view_link"];
	        this.can_share = source["can_share"];
	        this.is_shared_drive_item = source["is_shared_drive_item"];
	        this.account_domain = source["account_domain"];
	        this.account_is_workspace = source["account_is_workspace"];
	        this.general_access = this.convertValues(source["general_access"], ShareGeneralAccess);
	        this.permissions = this.convertValues(source["permissions"], SharePermission);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ShareLinkResult {
	    path: string;
	    name: string;
	    link: string;
	    error_code?: string;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new ShareLinkResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.name = source["name"];
	        this.link = source["link"];
	        this.error_code = source["error_code"];
	        this.error = source["error"];
	    }
	}
	export class ShareOpResult {
	    path: string;
	    name: string;
	    ok: boolean;
	    error_code?: string;
	    error?: string;
	
	    static createFrom(source: any = {}) {
	        return new ShareOpResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.name = source["name"];
	        this.ok = source["ok"];
	        this.error_code = source["error_code"];
	        this.error = source["error"];
	    }
	}
	
	export class TransferJobRecord {
	    id: string;
	    op_type: string;
	    src_kind: string;
	    tgt_kind: string;
	    items_json: string;
	    target_dir: string;
	    conflict_policy: string;
	    status: string;
	    // Go type: time
	    created_at: any;
	    // Go type: time
	    updated_at: any;
	    priority: number;
	    worker_count: number;
	    max_speed_mbps: number;
	    pause_reason?: string;
	    // Go type: time
	    resume_after?: any;
	
	    static createFrom(source: any = {}) {
	        return new TransferJobRecord(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.op_type = source["op_type"];
	        this.src_kind = source["src_kind"];
	        this.tgt_kind = source["tgt_kind"];
	        this.items_json = source["items_json"];
	        this.target_dir = source["target_dir"];
	        this.conflict_policy = source["conflict_policy"];
	        this.status = source["status"];
	        this.created_at = this.convertValues(source["created_at"], null);
	        this.updated_at = this.convertValues(source["updated_at"], null);
	        this.priority = source["priority"];
	        this.worker_count = source["worker_count"];
	        this.max_speed_mbps = source["max_speed_mbps"];
	        this.pause_reason = source["pause_reason"];
	        this.resume_after = this.convertValues(source["resume_after"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class TransferStatusSummary {
	    is_running: boolean;
	    is_paused: boolean;
	    processed: number;
	    total: number;
	    processed_bytes: number;
	    total_bytes: number;
	    speed_str: string;
	    current_file: string;
	    op_type: string;
	    queued_jobs: number;
	    active_job_id: string;
	
	    static createFrom(source: any = {}) {
	        return new TransferStatusSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.is_running = source["is_running"];
	        this.is_paused = source["is_paused"];
	        this.processed = source["processed"];
	        this.total = source["total"];
	        this.processed_bytes = source["processed_bytes"];
	        this.total_bytes = source["total_bytes"];
	        this.speed_str = source["speed_str"];
	        this.current_file = source["current_file"];
	        this.op_type = source["op_type"];
	        this.queued_jobs = source["queued_jobs"];
	        this.active_job_id = source["active_job_id"];
	    }
	}

}

export namespace shareservice {
	
	export class AuditEntry {
	    // Go type: time
	    ts: any;
	    level: string;
	    category: string;
	    event: string;
	    share_id?: string;
	    share_name?: string;
	    share_kind?: string;
	    remote_ip?: string;
	    path?: string;
	    bytes?: number;
	    status?: string;
	    detail?: string;
	
	    static createFrom(source: any = {}) {
	        return new AuditEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ts = this.convertValues(source["ts"], null);
	        this.level = source["level"];
	        this.category = source["category"];
	        this.event = source["event"];
	        this.share_id = source["share_id"];
	        this.share_name = source["share_name"];
	        this.share_kind = source["share_kind"];
	        this.remote_ip = source["remote_ip"];
	        this.path = source["path"];
	        this.bytes = source["bytes"];
	        this.status = source["status"];
	        this.detail = source["detail"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class LogQueryFilter {
	    level?: string;
	    category?: string;
	    share_id?: string;
	    remote_ip?: string;
	    query?: string;
	    limit?: number;
	
	    static createFrom(source: any = {}) {
	        return new LogQueryFilter(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.level = source["level"];
	        this.category = source["category"];
	        this.share_id = source["share_id"];
	        this.remote_ip = source["remote_ip"];
	        this.query = source["query"];
	        this.limit = source["limit"];
	    }
	}
	export class LogQueryResult {
	    entries: AuditEntry[];
	    log_dir: string;
	    total: number;
	
	    static createFrom(source: any = {}) {
	        return new LogQueryResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.entries = this.convertValues(source["entries"], AuditEntry);
	        this.log_dir = source["log_dir"];
	        this.total = source["total"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class RelaySyncStatus {
	    enabled: boolean;
	    connected: boolean;
	    provider?: string;
	    last_seq: number;
	    // Go type: time
	    last_sync_at?: any;
	    last_error?: string;
	    mirrored_jobs: number;
	    supervisor_invalidated?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new RelaySyncStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.enabled = source["enabled"];
	        this.connected = source["connected"];
	        this.provider = source["provider"];
	        this.last_seq = source["last_seq"];
	        this.last_sync_at = this.convertValues(source["last_sync_at"], null);
	        this.last_error = source["last_error"];
	        this.mirrored_jobs = source["mirrored_jobs"];
	        this.supervisor_invalidated = source["supervisor_invalidated"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class StatusInfo {
	    installed: boolean;
	    running: boolean;
	    ipc_connected: boolean;
	    auto_start_enabled: boolean;
	    os_service_type: string;
	    binary_available: boolean;
	    binary_path?: string;
	    data_dir: string;
	    pid?: number;
	    version?: string;
	    // Go type: time
	    started_at?: any;
	    uptime_sec?: number;
	    active_shares: number;
	    active_weblinks: number;
	    active_magnet_shares: number;
	    active_guests: number;
	    active_transfers: number;
	    listening_port?: number;
	    quick_tunnel_warning: boolean;
	    banned_ips_count: number;
	    // Go type: time
	    last_report_at?: any;
	    last_report_status?: string;
	    last_report_error?: string;
	    total_reports_sent: number;
	    total_alerts_sent: number;
	    last_error?: string;
	
	    static createFrom(source: any = {}) {
	        return new StatusInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.installed = source["installed"];
	        this.running = source["running"];
	        this.ipc_connected = source["ipc_connected"];
	        this.auto_start_enabled = source["auto_start_enabled"];
	        this.os_service_type = source["os_service_type"];
	        this.binary_available = source["binary_available"];
	        this.binary_path = source["binary_path"];
	        this.data_dir = source["data_dir"];
	        this.pid = source["pid"];
	        this.version = source["version"];
	        this.started_at = this.convertValues(source["started_at"], null);
	        this.uptime_sec = source["uptime_sec"];
	        this.active_shares = source["active_shares"];
	        this.active_weblinks = source["active_weblinks"];
	        this.active_magnet_shares = source["active_magnet_shares"];
	        this.active_guests = source["active_guests"];
	        this.active_transfers = source["active_transfers"];
	        this.listening_port = source["listening_port"];
	        this.quick_tunnel_warning = source["quick_tunnel_warning"];
	        this.banned_ips_count = source["banned_ips_count"];
	        this.last_report_at = this.convertValues(source["last_report_at"], null);
	        this.last_report_status = source["last_report_status"];
	        this.last_report_error = source["last_report_error"];
	        this.total_reports_sent = source["total_reports_sent"];
	        this.total_alerts_sent = source["total_alerts_sent"];
	        this.last_error = source["last_error"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

