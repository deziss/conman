package service

import (
	"bytes"
	"conman-backend/internal/config"
	"conman-backend/internal/models"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

type TrivyScanOutput struct {
	SchemaVersion int    `json:"SchemaVersion"`
	ArtifactName  string `json:"ArtifactName"`
	ArtifactType  string `json:"ArtifactType"`
	Results       []struct {
		Target          string `json:"Target"`
		Class           string `json:"Class"`
		Type            string `json:"Type"`
		Vulnerabilities []struct {
			VulnerabilityID  string `json:"VulnerabilityID"`
			PkgName          string `json:"PkgName"`
			InstalledVersion string `json:"InstalledVersion"`
			FixedVersion     string `json:"FixedVersion"`
			Severity         string `json:"Severity"`
			Title            string `json:"Title"`
			Description      string `json:"Description"`
			PrimaryURL       string `json:"PrimaryURL"`
			CVSS             map[string]struct {
				V3Score float64 `json:"V3Score"`
			} `json:"CVSS"`
		} `json:"Vulnerabilities"`
	} `json:"Results"`
}

type ImageScannerService struct {
	db       *gorm.DB
	activity *ActivityService
	mu       sync.Mutex
	inFlight map[string]chan struct{}
}

var (
	scannerInstance *ImageScannerService
	scannerOnce     sync.Once
)

func InitScannerService(db *gorm.DB, activity *ActivityService) *ImageScannerService {
	scannerOnce.Do(func() {
		scannerInstance = &ImageScannerService{
			db:       db,
			activity: activity,
			inFlight: make(map[string]chan struct{}),
		}
		// A crash mid-scan leaves rows stuck at status='scanning' forever
		// (nothing clears them in a new process); fail them at startup.
		scannerInstance.MarkStaleScansFailed(staleScanTimeout)
	})
	return scannerInstance
}

// staleScanTimeout is how long a scan row may sit in 'scanning' before it is
// treated as interrupted (trivy scans are hard-capped at 3 minutes).
const staleScanTimeout = 15 * time.Minute

// Immutable multi-platform Trivy 0.68.2 image index digest, verified from
// Aqua's official Docker Hub tag metadata on 2026-11-28:
// https://hub.docker.com/v2/repositories/aquasec/trivy/tags/0.68.2
const trivyImage = "aquasec/trivy@sha256:05d0126976bdedcd0782a0336f77832dbea1c81b9cc5e4b3a5ea5d2ec863aca7"

// MarkStaleScansFailed marks reports stuck in 'scanning' for longer than
// olderThan as failed, so the UI doesn't spin forever on scans interrupted by
// a server restart.
func (s *ImageScannerService) MarkStaleScansFailed(olderThan time.Duration) {
	if s.db == nil {
		return
	}
	res := s.db.Model(&models.VulnerabilityReport{}).
		Where("status = ? AND scanned_at < ?", "scanning", time.Now().Add(-olderThan)).
		Updates(map[string]interface{}{
			"status":        "failed",
			"error_message": "scan interrupted",
		})
	if res.Error != nil {
		log.Printf("[Scanner] Failed to clear stale scanning rows: %v", res.Error)
	} else if res.RowsAffected > 0 {
		log.Printf("[Scanner] Marked %d stale scanning report(s) as failed", res.RowsAffected)
	}
}

func GetScannerService() *ImageScannerService {
	return scannerInstance
}

// GetReport retrieves the latest completed vulnerability report for an image
func (s *ImageScannerService) GetReport(imageID, imageTag string) (*models.VulnerabilityReport, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	var report models.VulnerabilityReport
	query := s.db.Where("image_id = ? OR (image_tag = ? AND image_tag != '')", imageID, imageTag).
		Order("scanned_at desc")

	if err := query.First(&report).Error; err != nil {
		return nil, err
	}
	return &report, nil
}

// imageRefRe accepts the characters that legitimately appear in an image
// reference / repository:tag / digest. Anything else (spaces, shell or
// trivy-flag syntax) is rejected before the value reaches exec.Command.
var imageRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\-]{0,511}$`)

// ValidateImageRef rejects references that could be interpreted as CLI flags
// (leading '-') or that contain characters outside the OCI reference charset.
// Guarding here - rather than only in the HTTP handler - also protects the
// agent-proxied scan path, which calls ScanImage directly.
func ValidateImageRef(ref string) error {
	if ref == "" {
		return fmt.Errorf("no image reference provided")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("invalid image reference")
	}
	if !imageRefRe.MatchString(ref) {
		return fmt.Errorf("invalid image reference")
	}
	return nil
}

// trivyImageArgs builds the `image` subcommand argv, image reference last.
//
// offline adds the flags that stop Trivy from fetching its vulnerability
// database. It downloads one before the first scan, so on a host with no egress
// every scan fails after burning the timeout - the opposite of what
// "air-gapped scanning" has to mean. In offline mode Trivy reads only the
// database already in conman-trivy-cache, which the operator seeds out of band
// (docs/SECURITY.md). The flags go on the client even with `--server`, because
// the client is the process that would otherwise reach out.
func trivyImageArgs(imageRef string, offline bool, extra ...string) []string {
	args := []string{"image"}
	args = append(args, extra...)
	args = append(args, "--format", "json", "--quiet")
	if offline {
		args = append(args, "--skip-db-update", "--skip-java-db-update", "--offline-scan")
	}
	return append(args, imageRef)
}

// ScanImage runs a Trivy scan on the specified image and saves the results
func (s *ImageScannerService) ScanImage(ctx context.Context, imageRef, imageID string, force bool) (*models.VulnerabilityReport, error) {
	if imageRef == "" && imageID != "" {
		imageRef = imageID
	}
	if imageRef == "" {
		return nil, fmt.Errorf("no image reference or ID provided")
	}
	if err := ValidateImageRef(imageRef); err != nil {
		return nil, err
	}

	// 1. Check for cached report if not forcing re-scan
	if !force && s.db != nil {
		if existing, err := s.GetReport(imageID, imageRef); err == nil && existing != nil {
			if existing.Status == "completed" && time.Since(existing.ScannedAt) < 24*time.Hour {
				return existing, nil
			}
		}
	}

	// 2. Prevent concurrent scans of the same image
	s.mu.Lock()
	ch, running := s.inFlight[imageRef]
	if running {
		s.mu.Unlock()
		select {
		case <-ch:
			return s.GetReport(imageID, imageRef)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	doneChan := make(chan struct{})
	s.inFlight[imageRef] = doneChan
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.inFlight, imageRef)
		close(doneChan)
		s.mu.Unlock()
	}()

	// 3. Mark image as scanning in DB
	if s.db != nil {
		var existing models.VulnerabilityReport
		if err := s.db.Where("image_id = ? OR image_tag = ?", imageID, imageRef).First(&existing).Error; err == nil {
			existing.Status = "scanning"
			s.db.Save(&existing)
		} else {
			s.db.Create(&models.VulnerabilityReport{
				ImageID:   imageID,
				ImageTag:  imageRef,
				Status:    "scanning",
				Scanner:   "trivy",
				ScannedAt: time.Now(),
			})
		}
	}

	// 4. Execute Trivy scan
	scanCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	var stdout, stderr bytes.Buffer
	var cmd *exec.Cmd

	offline := config.AppConfig != nil && config.AppConfig.TrivyOffline

	// Priority A1: If conman-trivy managed container is running, execute directly inside it (fastest, zero spin-up)
	dockerPath, err := exec.LookPath("docker")
	if err == nil && dockerPath != "" && s.IsTrivyContainerRunning(scanCtx) {
		args := append([]string{"exec", "conman-trivy", "trivy"}, trivyImageArgs(imageRef, offline, "--server", "http://127.0.0.1:4954")...)
		cmd = exec.CommandContext(scanCtx, "docker", args...)
	} else if err == nil && dockerPath != "" {
		// Priority A2: On-demand docker container run
		args := append([]string{"run", "--rm",
			"-v", "/var/run/docker.sock:/var/run/docker.sock",
			"-v", "conman-trivy-cache:/root/.cache/",
			trivyImage}, trivyImageArgs(imageRef, offline)...)
		cmd = exec.CommandContext(scanCtx, "docker", args...)
	} else if trivyPath, err := exec.LookPath("trivy"); err == nil && trivyPath != "" {
		// Priority B: Native trivy CLI on host
		cmd = exec.CommandContext(scanCtx, "trivy", trivyImageArgs(imageRef, offline)...)
	} else {
		err := fmt.Errorf("neither docker nor trivy CLI found on host system")
		s.recordFailedScan(imageID, imageRef, err.Error())
		return nil, err
	}

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	log.Printf("[Scanner] Starting Trivy vulnerability scan for image: %s (%s)", imageRef, imageID)
	startTime := time.Now()
	runErr := cmd.Run()
	duration := time.Since(startTime)

	if runErr != nil {
		errMsg := stderr.String()
		if errMsg == "" {
			errMsg = runErr.Error()
		}
		log.Printf("[Scanner] Trivy scan failed for %s after %v: %s", imageRef, duration, errMsg)
		s.recordFailedScan(imageID, imageRef, errMsg)
		return nil, fmt.Errorf("trivy scan failed: %s", errMsg)
	}

	// 5. Parse Trivy output
	var trivyOut TrivyScanOutput
	if err := json.Unmarshal(stdout.Bytes(), &trivyOut); err != nil {
		log.Printf("[Scanner] Failed to parse Trivy output JSON: %v", err)
		s.recordFailedScan(imageID, imageRef, fmt.Sprintf("failed to parse trivy JSON: %v", err))
		return nil, fmt.Errorf("failed to parse trivy output: %w", err)
	}

	// 6. Aggregate vulnerability findings
	var items []models.VulnerabilityItem
	var crit, high, med, low, unk int

	for _, res := range trivyOut.Results {
		for _, v := range res.Vulnerabilities {
			sev := strings.ToUpper(v.Severity)
			switch sev {
			case "CRITICAL":
				crit++
			case "HIGH":
				high++
			case "MEDIUM":
				med++
			case "LOW":
				low++
			default:
				unk++
			}

			var score float64
			for _, cvss := range v.CVSS {
				if cvss.V3Score > 0 {
					score = cvss.V3Score
					break
				}
			}

			items = append(items, models.VulnerabilityItem{
				ID:               v.VulnerabilityID,
				VulnerabilityID:  v.VulnerabilityID,
				PkgName:          v.PkgName,
				PackageName:      v.PkgName,
				InstalledVersion: v.InstalledVersion,
				FixedVersion:     v.FixedVersion,
				Severity:         sev,
				Title:            v.Title,
				Description:      v.Description,
				PrimaryURL:       v.PrimaryURL,
				Score:            score,
			})
		}
	}

	itemsBytes, _ := json.Marshal(items)

	report := &models.VulnerabilityReport{
		ImageID:       imageID,
		ImageTag:      imageRef,
		Status:        "completed",
		Scanner:       "trivy",
		CriticalCount: crit,
		HighCount:     high,
		MediumCount:   med,
		LowCount:      low,
		UnknownCount:  unk,
		TotalCount:    len(items),
		ResultsJSON:   string(itemsBytes),
		ScannedAt:     time.Now(),
	}

	// 7. Persist report to database
	if s.db != nil {
		var existing models.VulnerabilityReport
		if err := s.db.Where("image_id = ? OR image_tag = ?", imageID, imageRef).First(&existing).Error; err == nil {
			report.ID = existing.ID
			s.db.Save(report)
		} else {
			s.db.Create(report)
		}

		// Record Audit Activity
		if s.activity != nil {
			sev := "info"
			if crit > 0 {
				sev = "critical"
			} else if high > 0 {
				sev = "warning"
			}

			go s.activity.RecordActivity(
				"", "", "image", "vulnerability_scan", sev,
				imageID, imageRef, "trivy-scanner", "system",
				fmt.Sprintf("Vulnerability scan completed for %s in %v: %d CVEs found (%d Critical, %d High, %d Medium, %d Low)",
					imageRef, duration.Round(time.Millisecond), len(items), crit, high, med, low),
				"", "", nil, time.Now(),
			)
		}
	}

	log.Printf("[Scanner] Completed Trivy scan for %s in %v: %d vulnerabilities (%d Critical, %d High)",
		imageRef, duration.Round(time.Millisecond), len(items), crit, high)

	return report, nil
}

func (s *ImageScannerService) recordFailedScan(imageID, imageRef, errMsg string) {
	if s.db == nil {
		return
	}
	var existing models.VulnerabilityReport
	if err := s.db.Where("image_id = ? OR image_tag = ?", imageID, imageRef).First(&existing).Error; err == nil {
		existing.Status = "failed"
		existing.ErrorMessage = errMsg
		existing.ScannedAt = time.Now()
		s.db.Save(&existing)
	} else {
		s.db.Create(&models.VulnerabilityReport{
			ImageID:      imageID,
			ImageTag:     imageRef,
			Status:       "failed",
			Scanner:      "trivy",
			ErrorMessage: errMsg,
			ScannedAt:    time.Now(),
		})
	}
}

// --- Trivy Container Stack Management ---

type TrivyStatus struct {
	Installed   bool   `json:"installed"`
	Running     bool   `json:"running"`
	ContainerID string `json:"container_id,omitempty"`
	Status      string `json:"status"` // "running", "stopped", "not_found"
	CacheSize   string `json:"cache_size"`
}

func (s *ImageScannerService) IsTrivyContainerRunning(ctx context.Context) bool {
	cmd := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.State.Status}}", "conman-trivy")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "running"
}

func (s *ImageScannerService) GetTrivyStatus(ctx context.Context) TrivyStatus {
	status := TrivyStatus{
		Installed: false,
		Running:   false,
		Status:    "not_found",
		CacheSize: "Unknown",
	}

	cmd := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.Id}}|{{.State.Status}}", "conman-trivy")
	out, err := cmd.Output()
	if err == nil {
		parts := strings.Split(strings.TrimSpace(string(out)), "|")
		if len(parts) >= 2 {
			status.Installed = true
			status.ContainerID = parts[0]
			status.Status = parts[1]
			status.Running = (parts[1] == "running")
		}
	}

	// Read cache size
	sizeCmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-v", "conman-trivy-cache:/cache", "alpine", "du", "-sh", "/cache")
	if sizeOut, err := sizeCmd.Output(); err == nil {
		fields := strings.Fields(string(sizeOut))
		if len(fields) > 0 {
			status.CacheSize = fields[0]
		}
	}

	return status
}

func (s *ImageScannerService) StartTrivyContainer(ctx context.Context) error {
	// Check if already running
	if s.IsTrivyContainerRunning(ctx) {
		return nil
	}

	// Check if container exists (stopped)
	checkCmd := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.State.Status}}", "conman-trivy")
	out, err := checkCmd.Output()
	if err == nil && strings.TrimSpace(string(out)) != "" {
		// Existing stopped container, start it
		startCmd := exec.CommandContext(ctx, "docker", "start", "conman-trivy")
		if startErr := startCmd.Run(); startErr != nil {
			// If starting fails, remove and recreate
			_ = exec.CommandContext(ctx, "docker", "rm", "-f", "conman-trivy").Run()
		} else {
			log.Printf("[Scanner] Started existing conman-trivy container")
			return nil
		}
	}

	// Create and run new conman-trivy server container
	// Connect to network cm-net if present, otherwise default bridge
	args := []string{
		"run", "-d",
		"--name", "conman-trivy",
		"--restart", "unless-stopped",
		"-v", "/var/run/docker.sock:/var/run/docker.sock",
		"-v", "conman-trivy-cache:/root/.cache/",
		trivyImage,
		// security: bind the trivy RPC to the container's own loopback.
		// Scans are driven via `docker exec ... --server http://127.0.0.1:4954`
		// (same network namespace), so nothing outside this container needs
		// the port; a 0.0.0.0 bind exposed the docker-socket-backed RPC to
		// every container on the attached network.
		"server", "--listen", "127.0.0.1:4954",
	}
	// In offline mode the server must not try to fetch a database either;
	// `--skip-update` makes it use whatever is mounted in the cache volume.
	if config.AppConfig != nil && config.AppConfig.TrivyOffline {
		args = append(args, "--skip-update")
	}

	runCmd := exec.CommandContext(ctx, "docker", args...)
	if runOut, err := runCmd.CombinedOutput(); err != nil {
		log.Printf("[Scanner] Failed to run conman-trivy container: %s (%v)", string(runOut), err)
		return fmt.Errorf("failed to start conman-trivy container: %s: %w", string(runOut), err)
	}

	log.Printf("[Scanner] Successfully launched conman-trivy container in server mode")
	return nil
}

func (s *ImageScannerService) StopTrivyContainer(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "docker", "rm", "-f", "conman-trivy")
	_ = cmd.Run()
	log.Printf("[Scanner] Stopped and removed conman-trivy container to reclaim memory")
	return nil
}

func (s *ImageScannerService) PruneTrivyCache(ctx context.Context) error {
	// Remove container first
	_ = s.StopTrivyContainer(ctx)
	// Remove volume
	cmd := exec.CommandContext(ctx, "docker", "volume", "rm", "-f", "conman-trivy-cache")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to prune trivy cache: %s", string(out))
	}
	log.Printf("[Scanner] Pruned conman-trivy-cache volume")
	return nil
}
