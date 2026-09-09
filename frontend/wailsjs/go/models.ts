export namespace config {
	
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

export namespace gdrive {
	
	export class CompareItem {
	    relative_path: string;
	    file_name: string;
	    is_dir: boolean;
	    local_path: string;
	    drive_id: string;
	    drive_parent_id: string;
	    local_size: number;
	    drive_size: number;
	    local_mtime: string;
	    drive_mtime: string;
	    status: string;
	    newer_side: string;
	    mime_type: string;
	
	    static createFrom(source: any = {}) {
	        return new CompareItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.relative_path = source["relative_path"];
	        this.file_name = source["file_name"];
	        this.is_dir = source["is_dir"];
	        this.local_path = source["local_path"];
	        this.drive_id = source["drive_id"];
	        this.drive_parent_id = source["drive_parent_id"];
	        this.local_size = source["local_size"];
	        this.drive_size = source["drive_size"];
	        this.local_mtime = source["local_mtime"];
	        this.drive_mtime = source["drive_mtime"];
	        this.status = source["status"];
	        this.newer_side = source["newer_side"];
	        this.mime_type = source["mime_type"];
	    }
	}
	export class CompareSummary {
	    total_items: number;
	    synced_count: number;
	    modified_count: number;
	    local_only_count: number;
	    drive_only_count: number;
	    conflict_count: number;
	    total_local_bytes: number;
	    total_drive_bytes: number;
	
	    static createFrom(source: any = {}) {
	        return new CompareSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.total_items = source["total_items"];
	        this.synced_count = source["synced_count"];
	        this.modified_count = source["modified_count"];
	        this.local_only_count = source["local_only_count"];
	        this.drive_only_count = source["drive_only_count"];
	        this.conflict_count = source["conflict_count"];
	        this.total_local_bytes = source["total_local_bytes"];
	        this.total_drive_bytes = source["total_drive_bytes"];
	    }
	}
	export class CompareResult {
	    summary: CompareSummary;
	    items: CompareItem[];
	
	    static createFrom(source: any = {}) {
	        return new CompareResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.summary = this.convertValues(source["summary"], CompareSummary);
	        this.items = this.convertValues(source["items"], CompareItem);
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

}

export namespace ncommander {
	
	export class FileEntry {
	    name: string;
	    full_path: string;
	    is_dir: boolean;
	    size: number;
	    size_display: string;
	    type_label: string;
	    // Go type: time
	    modified_utc?: any;
	    mod_time_str: string;
	    extension: string;
	    drive_id?: string;
	    mime_type?: string;
	
	    static createFrom(source: any = {}) {
	        return new FileEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.full_path = source["full_path"];
	        this.is_dir = source["is_dir"];
	        this.size = source["size"];
	        this.size_display = source["size_display"];
	        this.type_label = source["type_label"];
	        this.modified_utc = this.convertValues(source["modified_utc"], null);
	        this.mod_time_str = source["mod_time_str"];
	        this.extension = source["extension"];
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
	    }
	}

}

