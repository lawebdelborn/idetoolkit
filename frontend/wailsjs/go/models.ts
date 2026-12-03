export namespace activation {
	
	export class PublicState {
	    mainCode: string;
	    activated: boolean;
	    period?: string;
	    periodLabel?: string;
	    // Go type: time
	    expiresAt?: any;
	    timeRemainingDays?: number;
	    attemptsRemaining: number;
	    locked: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PublicState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mainCode = source["mainCode"];
	        this.activated = source["activated"];
	        this.period = source["period"];
	        this.periodLabel = source["periodLabel"];
	        this.expiresAt = this.convertValues(source["expiresAt"], null);
	        this.timeRemainingDays = source["timeRemainingDays"];
	        this.attemptsRemaining = source["attemptsRemaining"];
	        this.locked = source["locked"];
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
	export class TestResult {
	    valid: boolean;
	    period?: string;
	    periodLabel?: string;
	    reason?: string;
	
	    static createFrom(source: any = {}) {
	        return new TestResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.valid = source["valid"];
	        this.period = source["period"];
	        this.periodLabel = source["periodLabel"];
	        this.reason = source["reason"];
	    }
	}

}

export namespace config {
	
	export class Config {
	    version: string;
	    defaultOutputFolder?: string;
	    lastHARFile?: string;
	    lastUsedFolder_F1?: string;
	    lastUsedFolder_F2?: string;
	    lastUsedFolder_F3_source?: string;
	    lastUsedFolder_F3_dest?: string;
	    lastUsedFolder_F3_ai_source?: string;
	    lastUsedFolder_F3_ai_dest?: string;
	    logLevel?: string;
	    autoCheckUpdates: boolean;
	    debugMode?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Config(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.version = source["version"];
	        this.defaultOutputFolder = source["defaultOutputFolder"];
	        this.lastHARFile = source["lastHARFile"];
	        this.lastUsedFolder_F1 = source["lastUsedFolder_F1"];
	        this.lastUsedFolder_F2 = source["lastUsedFolder_F2"];
	        this.lastUsedFolder_F3_source = source["lastUsedFolder_F3_source"];
	        this.lastUsedFolder_F3_dest = source["lastUsedFolder_F3_dest"];
	        this.lastUsedFolder_F3_ai_source = source["lastUsedFolder_F3_ai_source"];
	        this.lastUsedFolder_F3_ai_dest = source["lastUsedFolder_F3_ai_dest"];
	        this.logLevel = source["logLevel"];
	        this.autoCheckUpdates = source["autoCheckUpdates"];
	        this.debugMode = source["debugMode"];
	    }
	}

}

export namespace main {
	
	export class ApplyResult {
	    ok: boolean;
	    restartHint: string;
	    errorMessage: string;
	    installerLaunched: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ApplyResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.restartHint = source["restartHint"];
	        this.errorMessage = source["errorMessage"];
	        this.installerLaunched = source["installerLaunched"];
	    }
	}
	export class PixelbinTestResult {
	    ok: boolean;
	    reason: string;
	
	    static createFrom(source: any = {}) {
	        return new PixelbinTestResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.reason = source["reason"];
	    }
	}
	export class UpdateResult {
	    status: string;
	    currentVersion: string;
	    latestVersion: string;
	    releaseNotes: string;
	    errorMessage: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.status = source["status"];
	        this.currentVersion = source["currentVersion"];
	        this.latestVersion = source["latestVersion"];
	        this.releaseNotes = source["releaseNotes"];
	        this.errorMessage = source["errorMessage"];
	    }
	}

}

export namespace pdf {
	
	export class Result {
	    outputPath: string;
	    images: number;
	    sizeBytes: number;
	    durationMs: number;
	    fontUsed: string;
	
	    static createFrom(source: any = {}) {
	        return new Result(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.outputPath = source["outputPath"];
	        this.images = source["images"];
	        this.sizeBytes = source["sizeBytes"];
	        this.durationMs = source["durationMs"];
	        this.fontUsed = source["fontUsed"];
	    }
	}

}

export namespace scraper {
	
	export class ScrapeResult {
	    ref: string;
	    outputFolder: string;
	    yamlPath: string;
	    mediaFolder: string;
	    imageCount: number;
	    imageFailures?: string[];
	    durationMillis: number;
	
	    static createFrom(source: any = {}) {
	        return new ScrapeResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ref = source["ref"];
	        this.outputFolder = source["outputFolder"];
	        this.yamlPath = source["yamlPath"];
	        this.mediaFolder = source["mediaFolder"];
	        this.imageCount = source["imageCount"];
	        this.imageFailures = source["imageFailures"];
	        this.durationMillis = source["durationMillis"];
	    }
	}
	export class ValidateHARResult {
	    valid: boolean;
	    reason: string;
	    cookies: number;
	    missingCritical?: string[];
	
	    static createFrom(source: any = {}) {
	        return new ValidateHARResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.valid = source["valid"];
	        this.reason = source["reason"];
	        this.cookies = source["cookies"];
	        this.missingCritical = source["missingCritical"];
	    }
	}

}

export namespace watermark {
	
	export class FailedImage {
	    name: string;
	    reason: string;
	
	    static createFrom(source: any = {}) {
	        return new FailedImage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.reason = source["reason"];
	    }
	}
	export class Result {
	    pass: string;
	    total: number;
	    success: number;
	    failed: number;
	    skipped: number;
	    outputDir: string;
	    failedList?: FailedImage[];
	    duration: number;
	    creditsUsed: number;
	
	    static createFrom(source: any = {}) {
	        return new Result(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.pass = source["pass"];
	        this.total = source["total"];
	        this.success = source["success"];
	        this.failed = source["failed"];
	        this.skipped = source["skipped"];
	        this.outputDir = source["outputDir"];
	        this.failedList = this.convertValues(source["failedList"], FailedImage);
	        this.duration = source["duration"];
	        this.creditsUsed = source["creditsUsed"];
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

