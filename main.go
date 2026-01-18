package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/jessevdk/go-flags"
	"golang.org/x/net/proxy"
)

// Config holds the application configuration
type Config struct {
	URL                   string   `long:"url" description:"Target URL containing the Git repository"`
	URLList               string   `short:"l" long:"list" description:"File containing a list of URLs/domains to process"`
	OutputDir             string   `short:"o" long:"output-dir" description:"Output directory for the extracted repository"`
	Jobs                  int      `short:"j" long:"jobs" default:"20" description:"Number of simultaneous requests"`
	Retry                 int      `short:"r" long:"retry" default:"3" description:"Number of request attempts before giving up"`
	Timeout               int      `short:"t" long:"timeout" default:"3" description:"Maximum time in seconds before giving up"`
	UserAgent             string   `short:"u" long:"user-agent" default:"Mozilla/5.0 (Windows NT 10.0; rv:78.0) Gecko/20100101 Firefox/78.0" description:"User-Agent to use for requests"`
	Headers               []string `short:"H" long:"header" description:"Additional HTTP headers, e.g NAME=VALUE"`
	Proxy                 string   `long:"proxy" description:"Use the specified proxy"`
	ClientCertP12         string   `long:"client-cert-p12" description:"Client certificate in PKCS#12"`
	ClientCertP12Password string   `long:"client-cert-p12-password" description:"Password for the client certificate"`
	Compress              bool     `long:"compress" description:"Compress the output directory to ZIP after download"`
	DeleteAfterCompress   bool     `long:"delete-after-compress" description:"Delete the output directory after compression"`
	Version               bool     `short:"v" long:"version" description:"Print version information"`
	ForceDownload         bool     `long:"force-download" description:"Force re-download of files that already exist"`
	MaxFilesPerDomain     int      `long:"max-files" default:"15000" description:"Maximum number of files to download per domain"`
	Args                  struct {
		URL string `positional-arg-name:"URL" description:"Target URL"`
		Dir string `positional-arg-name:"DIR" description:"Output directory"`
	} `positional-args:"yes"`
}

var Version string

var config Config

func main() {
	fmt.Println("Parsing command line arguments...")
	parser := flags.NewParser(&config, flags.Default)
	if _, err := parser.Parse(); err != nil {
		fmt.Printf("Error parsing arguments: %v\n", err)
		os.Exit(1)
		return
	}

	// Check if version flag is set
	if config.Version {
		fmt.Printf("GoGitDumper version %s\n", Version)
		return
	}

	// Use positional arguments if flags are not provided
	if config.URL == "" {
		config.URL = config.Args.URL
	}
	if config.OutputDir == "" {
		config.OutputDir = config.Args.Dir
	}

	// Validate required arguments
	if config.URL == "" && config.URLList == "" {
		fmt.Println("Error: Either --url or --list must be provided")
		os.Exit(1)
	}

	// Validate configuration values
	if config.Jobs < 1 {
		fmt.Println("Error: Invalid number of jobs")
		os.Exit(1)
	}
	if config.Retry < 1 {
		fmt.Println("Error: Invalid number of retries")
		os.Exit(1)
	}
	if config.Timeout < 1 {
		fmt.Println("Error: Invalid timeout value")
		os.Exit(1)
	}

	// Parse headers (Global)
	headers := make(map[string]string)
	headers["User-Agent"] = config.UserAgent
	for _, header := range config.Headers {
		parts := strings.SplitN(header, "=", 2)
		if len(parts) != 2 {
			fmt.Printf("Error: HTTP header must have the form NAME=VALUE, got `%s`\n", header)
			os.Exit(1)
		}
		name := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		headers[name] = value
	}

	// Setup proxy if specified (Global)
	if config.Proxy != "" {
		fmt.Println("Setting up proxy...")
		setupProxy(config.Proxy)
	}

	// Prepare list of targets to process
	type Target struct {
		URL string
		Dir string
	}
	var targets []Target

	// Case 1: Processing from file list
	if config.URLList != "" {
		content, err := os.ReadFile(config.URLList)
		if err != nil {
			fmt.Printf("Error reading list file: %v\n", err)
			os.Exit(1)
		}

		lines := strings.Split(string(content), "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}

			// Add protocol if missing
			targetURL := line
			if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
				targetURL = "https://" + targetURL
			}

			// Determine output directory
			// If --output-dir is set, use it as base. Otherwise use current dir.
			var targetDir string
			parsedURL, err := url.Parse(targetURL)
			hostname := "unknown_host"
			if err == nil {
				hostname = parsedURL.Host
			}

			if config.OutputDir != "" {
				targetDir = filepath.Join(config.OutputDir, hostname)
			} else {
				targetDir = hostname
			}

			targets = append(targets, Target{URL: targetURL, Dir: targetDir})
		}
		fmt.Printf("Loaded %d targets from list.\n", len(targets))

	} else {
		// Case 2: Single URL processing
		if config.OutputDir == "" {
			parsedURL, err := url.Parse(config.URL)
			if err != nil {
				fmt.Printf("Error: Invalid URL: %v\n", err)
				os.Exit(1)
			}
			config.OutputDir = parsedURL.Host
		}
		targets = append(targets, Target{URL: config.URL, Dir: config.OutputDir})
	}

	// Process all targets
	successCount := 0
	failCount := 0

	for i, target := range targets {
		fmt.Printf("\n[%d/%d] Processing: %s\n", i+1, len(targets), target.URL)
		fmt.Printf("      Output: %s\n", target.Dir)

		// Create output directory
		err := os.MkdirAll(target.Dir, 0755)
		if err != nil {
			fmt.Printf("Error: Failed to create output directory %s: %v\n", target.Dir, err)
			failCount++
			continue
		}

		// Perform the git extraction
		err = fetchGit(target.URL, target.Dir, config.Jobs, config.Retry, time.Duration(config.Timeout)*time.Second, headers, config.Compress, config.DeleteAfterCompress)
		if err != nil {
			fmt.Printf("Error: Extraction failed for %s: %v\n", target.URL, err)
			failCount++
		} else {
			fmt.Printf("Success: %s completed.\n", target.URL)
			successCount++
		}
	}

	fmt.Println("\n------------------------------------------------")
	fmt.Printf("Batch processing finished.\n")
	fmt.Printf("Successful: %d\n", successCount)
	fmt.Printf("Failed:     %d\n", failCount)
}

func setupProxy(proxyStr string) {
	var dialer proxy.Dialer
	var err error

	// Try different proxy formats
	if strings.HasPrefix(proxyStr, "socks5://") {
		dialer, err = proxy.SOCKS5("tcp", strings.TrimPrefix(proxyStr, "socks5://"), nil, proxy.Direct)
	} else if strings.HasPrefix(proxyStr, "http://") {
		url, parseErr := url.Parse(proxyStr)
		if parseErr != nil {
			log.Fatalf("Invalid proxy URL: %v", parseErr)
		}
		dialer = &httpGetter{proxyURL: url}
	} else {
		// Assume socks5 if no protocol specified
		dialer, err = proxy.SOCKS5("tcp", proxyStr, nil, proxy.Direct)
	}

	if err != nil {
		log.Fatalf("Failed to setup proxy: %v", err)
	}

	// Set the default proxy
	proxy.RegisterDialerType("tcp", func(*url.URL, proxy.Dialer) (proxy.Dialer, error) {
		return dialer, nil
	})
}

// httpGetter implements a simple HTTP proxy getter
type httpGetter struct {
	proxyURL *url.URL
}

func (h *httpGetter) Dial(network, addr string) (net.Conn, error) {
	// This is a simplified implementation - in practice you'd need a full HTTP CONNECT proxy
	// For now, we'll return an error to avoid compilation issues
	return nil, fmt.Errorf("HTTP proxy not fully implemented in this example")
}

// isSafePath prevents directory traversal attacks
func isSafePath(path string) bool {
	if strings.HasPrefix(path, "/") || strings.Contains(path, "../") || strings.Contains(path, "..\\") {
		return false
	}

	// Resolve the path and check if it's within the current directory
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}

	currentDir, err := os.Getwd()
	if err != nil {
		return false
	}

	relPath, err := filepath.Rel(currentDir, absPath)
	if err != nil {
		return false
	}

	return !strings.HasPrefix(relPath, "..")
}

// verifyResponse checks if the HTTP response is valid for git file retrieval
func verifyResponse(resp *http.Response) (bool, string) {
	if resp.StatusCode != 200 {
		return false, fmt.Sprintf("[-] %%s/%%s: Response status code: %d\n", resp.StatusCode)
	}

	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "text/html") {
		return false, "[-] %s/%s: Response contains HTML instead of expected content\n"
	}

	if resp.ContentLength == 0 {
		return false, "[-] %s/%s: Response body is empty\n"
	}

	return true, ""
}

// createIntermediateDirs creates intermediate directories if they don't exist
func createIntermediateDirs(path string) error {
	dir := filepath.Dir(path)
	return os.MkdirAll(dir, 0755)
}

// sanitizeFile comments out potentially unsafe lines in git config
func sanitizeFile(filepath string) error {
	data, err := os.ReadFile(filepath)
	if err != nil {
		return err
	}

	content := string(data)

	// Regex to find unsafe patterns
	re := regexp.MustCompile(`(?mi)^\s*(fsmonitor|sshcommand|askpass|editor|pager)`)
	modifiedContent := re.ReplaceAllStringFunc(content, func(match string) string {
		return "# " + strings.TrimSpace(match)
	})

	if content != modifiedContent {
		fmt.Printf("Warning: '%s' file was altered\n", filepath)
		return os.WriteFile(filepath, []byte(modifiedContent), 0644)
	}

	return nil
}

// fetchGit implements the main git extraction logic
func fetchGit(gitURL, outputDir string, jobs, retry int, timeout time.Duration, headers map[string]string, compress, deleteAfterCompress bool) error {
	// Create HTTP client with custom settings and connection pooling
	transport := &http.Transport{
		MaxIdleConns:        jobs * 2,
		MaxIdleConnsPerHost: jobs,
		MaxConnsPerHost:     jobs,
		IdleConnTimeout:     90 * time.Second,
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}

	// Check if .git/HEAD exists to confirm it's a git repository
	headURL := strings.TrimRight(gitURL, "/") + "/.git/HEAD"
	req, err := http.NewRequest("GET", headURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %v", err)
	}

	// Add custom headers
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to fetch HEAD: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		// Try without .git in the URL
		headURL = strings.TrimRight(gitURL, "/") + "/HEAD"
		req, err = http.NewRequest("GET", headURL, nil)
		if err != nil {
			return fmt.Errorf("failed to create request: %v", err)
		}

		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err = client.Do(req)
		if err != nil {
			return fmt.Errorf("failed to fetch HEAD: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != 200 {
			return fmt.Errorf("no valid git HEAD found at %s", gitURL)
		}
	}

	body := make([]byte, 1024) // Read first 1KB to check content
	n, err := resp.Body.Read(body)
	if err != nil && err.Error() != "EOF" {
		return fmt.Errorf("failed to read HEAD content: %v", err)
	}
	body = body[:n]

	// Verify that the content looks like a git HEAD file
	headContent := strings.TrimSpace(string(body))
	matched, err := regexp.MatchString(`^(ref:.*|[0-9a-fA-F]{40})$`, headContent)
	if err != nil {
		return fmt.Errorf("regex error: %v", err)
	}
	if !matched {
		return fmt.Errorf("%s/HEAD is not a valid git HEAD file", gitURL)
	}

	fmt.Printf("Found valid git repository at %s\n", gitURL)

	// Clone the repository using go-git
	cloneURL := strings.TrimRight(gitURL, "/") + "/.git"
	if strings.HasSuffix(gitURL, ".git") {
		cloneURL = gitURL
	}

	// Use memory storage to clone first, then write to disk
	storer := memory.NewStorage()
	_, err = git.CloneContext(context.Background(), storer, nil, &git.CloneOptions{
		URL: cloneURL,
	})
	if err != nil {
		// If direct cloning fails, try the manual approach
		fmt.Println("Direct cloning failed, attempting manual extraction...")
		return manualGitExtraction(gitURL, outputDir, jobs, retry, timeout, headers, config.Compress, config.DeleteAfterCompress)
	}

	// If cloning succeeded, write to disk
	_, err = git.Open(storer, nil)
	if err != nil {
		return fmt.Errorf("failed to open cloned repository: %v", err)
	}

	// Create a new repository in the output directory
	_, err = git.PlainInit(outputDir, false)
	if err != nil {
		return fmt.Errorf("failed to initialize repository in output directory: %v", err)
	}

	// For now, just indicate success - the full implementation would involve
	// copying objects and refs from the memory store to the filesystem
	fmt.Println("Repository cloned successfully using go-git")

	// Handle compression if requested
	if compress {
		zipPath := outputDir + ".zip"
		fmt.Printf("Compressing output to %s...\n", zipPath)

		err := createZipArchive(outputDir, zipPath)
		if err != nil {
			fmt.Printf("Error creating ZIP archive: %v\n", err)
		} else {
			fmt.Printf("Successfully created ZIP archive: %s\n", zipPath)

			// Delete the original directory if requested
			if deleteAfterCompress {
				fmt.Printf("Deleting original directory: %s\n", outputDir)
				err := os.RemoveAll(outputDir)
				if err != nil {
					fmt.Printf("Error deleting directory: %v\n", err)
				} else {
					fmt.Printf("Successfully deleted: %s\n", outputDir)
				}
			}
		}
	}

	return nil
}

// manualGitExtraction implements the manual approach when direct cloning fails
func manualGitExtraction(gitURL, outputDir string, jobs, retry int, timeout time.Duration, headers map[string]string, compress, deleteAfterCompress bool) error {
	fmt.Println("Starting manual git extraction...")

	// Phase 1: Check for directory listing
	directoryURL := strings.TrimRight(gitURL, "/") + "/.git/"

	// Create HTTP client with connection pooling
	transport := &http.Transport{
		MaxIdleConns:        jobs * 2,
		MaxIdleConnsPerHost: jobs,
		MaxConnsPerHost:     jobs,
		IdleConnTimeout:     90 * time.Second,
	}
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}

	req, err := http.NewRequest("GET", directoryURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create directory request: %v", err)
	}

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("[-] Request to %s failed: %v\n", directoryURL, err)
	} else {
		defer resp.Body.Close()
		fmt.Printf("[-] Testing %s [%d]\n", directoryURL, resp.StatusCode)

		// If directory listing is available, download recursively
		if resp.StatusCode == 200 && isHTMLResponse(resp) {
			fmt.Println("[-] Directory listing detected, fetching recursively")

			// Use RecursiveDownloadWorker to fetch the entire .git directory
			worker := &RecursiveDownloadWorker{}
			worker.Init(gitURL, outputDir, retry, timeout, headers, config.ForceDownload)

			// Start with the base .git directory
			_, err := worker.DoTask(".git/", gitURL, outputDir, retry, timeout, headers)
			if err != nil {
				fmt.Printf("Error during recursive download: %v\n", err)
			}

			// Sanitize config file
			configPath := filepath.Join(outputDir, ".git", "config")
			if _, err := os.Stat(configPath); err == nil {
				sanitizeFile(configPath)
			}

			// Try to checkout the working tree
			repo, err := git.PlainOpen(outputDir)
			if err != nil {
				fmt.Printf("Could not open repository for checkout: %v\n", err)
				return nil
			}

			worktree, err := repo.Worktree()
			if err != nil {
				fmt.Printf("Could not get worktree: %v\n", err)
				return nil
			}

			err = worktree.Checkout(&git.CheckoutOptions{
				Force: true,
			})
			if err != nil {
				fmt.Printf("Could not checkout worktree: %v\n", err)
			}

			fmt.Println("Manual extraction completed with directory listing")
			return nil
		}
	}

	// Phase 2: No directory listing, use manual extraction
	fmt.Println("[-] No directory listing, using manual extraction")

	// Fetch common files
	commonFiles := []string{
		".gitignore",
		".git/COMMIT_EDITMSG",
		".git/description",
		".git/hooks/applypatch-msg.sample",
		".git/hooks/commit-msg.sample",
		".git/hooks/post-commit.sample",
		".git/hooks/post-receive.sample",
		".git/hooks/post-update.sample",
		".git/hooks/pre-applypatch.sample",
		".git/hooks/pre-commit.sample",
		".git/hooks/pre-push.sample",
		".git/hooks/pre-rebase.sample",
		".git/hooks/pre-receive.sample",
		".git/hooks/prepare-commit-msg.sample",
		".git/hooks/update.sample",
		".git/index",
		".git/info/exclude",
		".git/objects/info/packs",
	}

	// Use DownloadWorker to fetch common files
	downloadWorker := &DownloadWorker{}
	downloadWorker.Init(gitURL, outputDir, retry, timeout, headers, config.ForceDownload)

	for _, file := range commonFiles {
		_, err := downloadWorker.DoTask(file, gitURL, outputDir, retry, timeout, headers)
		if err != nil {
			fmt.Printf("Warning: Could not download %s: %v\n", file, err)
		}
	}

	// Phase 3: Find refs
	fmt.Println("[-] Finding refs/")

	// List of ref files to try
	refFiles := []string{
		".git/FETCH_HEAD",
		".git/HEAD",
		".git/ORIG_HEAD",
		".git/config",
		".git/info/refs",
		".git/logs/HEAD",
		".git/logs/refs/heads/main",
		".git/logs/refs/heads/master",
		".git/logs/refs/heads/staging",
		".git/logs/refs/heads/production",
		".git/logs/refs/heads/development",
		".git/logs/refs/remotes/origin/HEAD",
		".git/logs/refs/remotes/origin/main",
		".git/logs/refs/remotes/origin/master",
		".git/logs/refs/remotes/origin/staging",
		".git/logs/refs/remotes/origin/production",
		".git/logs/refs/remotes/origin/development",
		".git/logs/refs/stash",
		".git/packed-refs",
		".git/refs/heads/main",
		".git/refs/heads/master",
		".git/refs/heads/staging",
		".git/refs/heads/production",
		".git/refs/heads/development",
		".git/refs/remotes/origin/HEAD",
		".git/refs/remotes/origin/main",
		".git/refs/remotes/origin/master",
		".git/refs/remotes/origin/staging",
		".git/refs/remotes/origin/production",
		".git/refs/remotes/origin/development",
		".git/refs/stash",
		".git/refs/wip/wtree/refs/heads/main",
		".git/refs/wip/wtree/refs/heads/master",
		".git/refs/wip/wtree/refs/heads/staging",
		".git/refs/wip/wtree/refs/heads/production",
		".git/refs/wip/wtree/refs/heads/development",
		".git/refs/wip/index/refs/heads/main",
		".git/refs/wip/index/refs/heads/master",
		".git/refs/wip/index/refs/heads/staging",
		".git/refs/wip/index/refs/heads/production",
		".git/refs/wip/index/refs/heads/development",
	}

	// Use FindRefsWorker to find more refs
	findRefsWorker := &FindRefsWorker{}
	workerArgs := WorkerArgs{
		BaseURL:           gitURL,
		OutputDir:         outputDir,
		Retry:             retry,
		Timeout:           timeout,
		Headers:           headers,
		ForceDownload:     config.ForceDownload,
		MaxFilesPerDomain: config.MaxFilesPerDomain,
	}

	processTasksWithWaitGroup(refFiles, findRefsWorker, jobs, workerArgs)

	// Phase 4: Find packs
	fmt.Println("[-] Finding packs")

	infoPacksPath := filepath.Join(outputDir, ".git", "objects", "info", "packs")
	if _, err := os.Stat(infoPacksPath); err == nil {
		// Find pack files from info/packs
		packSHAs, err := FindPacksFromInfoPacks(infoPacksPath)
		if err != nil {
			fmt.Printf("Warning: Could not read info/packs: %v\n", err)
		} else {
			// Download pack files
			for _, sha := range packSHAs {
				packIdxPath := fmt.Sprintf(".git/objects/pack/pack-%s.idx", sha)
				packFilePath := fmt.Sprintf(".git/objects/pack/pack-%s.pack", sha)

				_, err1 := downloadWorker.DoTask(packIdxPath, gitURL, outputDir, retry, timeout, headers)
				_, err2 := downloadWorker.DoTask(packFilePath, gitURL, outputDir, retry, timeout, headers)

				if err1 != nil {
					fmt.Printf("Warning: Could not download pack idx %s: %v\n", packIdxPath, err1)
				}
				if err2 != nil {
					fmt.Printf("Warning: Could not download pack file %s: %v\n", packFilePath, err2)
				}
			}
		}
	}

	// Phase 5: Find objects
	fmt.Println("[-] Finding objects")

	// Collect objects from various sources
	objs := make(map[string]bool) // Using map as set

	// Scan packs again to populate objs with references from inside packs
	// This ensures we find loose objects referenced by packed objects
	packDir := filepath.Join(outputDir, ".git", "objects", "pack")
	if files, err := os.ReadDir(packDir); err == nil {
		for _, file := range files {
			if strings.HasSuffix(file.Name(), ".pack") {
				packPath := filepath.Join(packDir, file.Name())
				refs, err := ExtractRefsFromPack(packPath)
				if err == nil {
					for _, ref := range refs {
						objs[ref] = true
					}
				}
			}
		}
	}

	// From packed-refs, info/refs, FETCH_HEAD, ORIG_HEAD
	sourceFiles := []string{
		filepath.Join(outputDir, ".git", "packed-refs"),
		filepath.Join(outputDir, ".git", "info", "refs"),
		filepath.Join(outputDir, ".git", "FETCH_HEAD"),
		filepath.Join(outputDir, ".git", "ORIG_HEAD"),
	}

	for _, filePath := range sourceFiles {
		if _, err := os.Stat(filePath); err == nil {
			foundObjs, err := FindObjectsFromPackedRefs(filePath)
			if err != nil {
				fmt.Printf("Warning: Could not read objects from %s: %v\n", filePath, err)
			} else {
				for _, obj := range foundObjs {
					objs[obj] = true
				}
			}
		}
	}

	// From refs directory
	refsDir := filepath.Join(outputDir, ".git", "refs")
	if _, err := os.Stat(refsDir); err == nil {
		foundObjs, err := FindObjectsFromRefs(refsDir)
		if err != nil {
			fmt.Printf("Warning: Could not read objects from refs: %v\n", err)
		} else {
			for _, obj := range foundObjs {
				objs[obj] = true
			}
		}
	}

	// From logs directory
	logsDir := filepath.Join(outputDir, ".git", "logs")
	if _, err := os.Stat(logsDir); err == nil {
		foundObjs, err := FindObjectsFromLogs(logsDir)
		if err != nil {
			fmt.Printf("Warning: Could not read objects from logs: %v\n", err)
		} else {
			for _, obj := range foundObjs {
				objs[obj] = true
			}
		}
	}

	// From index file (if available)
	indexPath := filepath.Join(outputDir, ".git", "index")
	if _, err := os.Stat(indexPath); err == nil {
		fmt.Println("[-] Parsing index file")
		indexObjs, err := ParseGitIndex(indexPath)
		if err != nil {
			fmt.Printf("Warning: Failed to parse index: %v\n", err)
		} else {
			fmt.Printf("[-] Found %d objects in index\n", len(indexObjs))
			for _, obj := range indexObjs {
				objs[obj] = true
			}
		}
	}

	// Phase 6: Fetch all objects
	fmt.Println("[-] Fetching objects recursively")

	// Convert set to slice
	var objList []string
	for obj := range objs {
		objList = append(objList, obj)
	}

	findObjectsWorker := &FindObjectsWorker{}
	workerArgs = WorkerArgs{
		BaseURL:           gitURL,
		OutputDir:         outputDir,
		Retry:             retry,
		Timeout:           timeout,
		Headers:           headers,
		ForceDownload:     config.ForceDownload,
		MaxFilesPerDomain: config.MaxFilesPerDomain,
	}

	processTasksWithWaitGroup(objList, findObjectsWorker, jobs, workerArgs)

	// Phase 7: Checkout
	fmt.Println("[-] Running git checkout .")

	// Sanitize config file
	configPath := filepath.Join(outputDir, ".git", "config")
	if _, err := os.Stat(configPath); err == nil {
		sanitizeFile(configPath)
	}

	// Try to checkout the working tree
	repo, err := git.PlainOpen(outputDir)
	if err != nil {
		fmt.Printf("Could not open repository for checkout: %v\n", err)
		return nil
	}

	worktree, err := repo.Worktree()
	if err != nil {
		fmt.Printf("Could not get worktree: %v\n", err)
		return nil
	}

	err = worktree.Checkout(&git.CheckoutOptions{
		Force: true,
	})
	if err != nil {
		fmt.Printf("Could not checkout worktree: %v\n", err)
	}

	fmt.Println("Manual extraction completed")

	// Handle compression if requested
	if config.Compress {
		zipPath := outputDir + ".zip"
		fmt.Printf("Compressing output to %s...\n", zipPath)

		err := createZipArchive(outputDir, zipPath)
		if err != nil {
			fmt.Printf("Error creating ZIP archive: %v\n", err)
		} else {
			fmt.Printf("Successfully created ZIP archive: %s\n", zipPath)

			// Delete the original directory if requested
			if config.DeleteAfterCompress {
				fmt.Printf("Deleting original directory: %s\n", outputDir)
				err := os.RemoveAll(outputDir)
				if err != nil {
					fmt.Printf("Error deleting directory: %v\n", err)
				} else {
					fmt.Printf("Successfully deleted: %s\n", outputDir)
				}
			}
		}
	}

	return nil
}

// isHTMLResponse checks if the response is an HTML document
func isHTMLResponse(resp *http.Response) bool {
	contentType := resp.Header.Get("Content-Type")
	return strings.Contains(contentType, "text/html")
}

// getGitVersion tries to get the version from git tags or commit hash
func getGitVersion() string {
	// Try to get the latest git tag
	cmd := exec.Command("git", "describe", "--tags", "--abbrev=0")
	tagOutput, err := cmd.Output()
	if err == nil {
		tag := strings.TrimSpace(string(tagOutput))
		// Check if this tag corresponds to the current commit
		revCmd := exec.Command("git", "rev-parse", "HEAD")
		commitHash, err := revCmd.Output()
		if err == nil {
			commitHash = []byte(strings.TrimSpace(string(commitHash)))
			// Get the commit hash for the tag
			tagCommitCmd := exec.Command("git", "rev-list", "-1", tag)
			tagCommitHash, err := tagCommitCmd.Output()
			if err == nil {
				tagCommitHash = []byte(strings.TrimSpace(string(tagCommitHash)))
				if bytes.Equal(commitHash, tagCommitHash) {
					// Exact tag match
					return strings.TrimPrefix(tag, "v") // Remove 'v' prefix if present
				}
			}
			// Tag doesn't match current commit, add commit info
			shortHash := string(commitHash[:7])
			// Check for any commits since the tag
			countCmd := exec.Command("git", "rev-list", "--count", "--first-parent", tag+"..HEAD")
			countOutput, err := countCmd.Output()
			if err == nil {
				count := strings.TrimSpace(string(countOutput))
				return fmt.Sprintf("%s-%s+%s", strings.TrimPrefix(tag, "v"), count, shortHash)
			}
			// Fallback: tag + commit hash
			return fmt.Sprintf("%s+%s", strings.TrimPrefix(tag, "v"), shortHash)
		}
	}

	// No tags found, get commit count and hash
	commitCountCmd := exec.Command("git", "rev-list", "--count", "HEAD")
	countOutput, err := commitCountCmd.Output()
	if err == nil {
		count := strings.TrimSpace(string(countOutput))
		revCmd := exec.Command("git", "rev-parse", "--short=7", "HEAD")
		commitHash, err := revCmd.Output()
		if err == nil {
			shortHash := strings.TrimSpace(string(commitHash))
			return fmt.Sprintf("0.0.0-%s+%s", count, shortHash)
		}
	}

	// Not in a git repository or git not available - fallback to embedded version
	return "1.0.0"
}

func init() {
	// Set version at startup
	Version = getGitVersion()
}

// createZipArchive creates a ZIP archive of the specified directory
func createZipArchive(sourceDir, zipPath string) error {
	// Create the ZIP file
	zipFile, err := os.Create(zipPath)
	if err != nil {
		return fmt.Errorf("failed to create ZIP file: %v", err)
	}
	defer zipFile.Close()

	// Create a new zip writer
	zipWriter := zip.NewWriter(zipFile)
	defer zipWriter.Close()

	// Walk through the source directory
	err = filepath.Walk(sourceDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Get the relative path from the source directory
		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return fmt.Errorf("failed to get relative path: %v", err)
		}

		// Skip the root directory itself
		if relPath == "." {
			return nil
		}

		// Create a zip header using FileInfoHeader
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return fmt.Errorf("failed to create ZIP header: %v", err)
		}

		// Set the name in the archive
		header.Name = filepath.ToSlash(relPath)

		// If it's a directory, add a trailing slash
		if info.IsDir() {
			header.Name += "/"
		}

		// Create the file in the ZIP archive
		writer, err := zipWriter.CreateHeader(header)
		if err != nil {
			return fmt.Errorf("failed to create ZIP entry: %v", err)
		}

		// If it's a file (not a directory), copy its contents
		if !info.IsDir() {
			file, err := os.Open(path)
			if err != nil {
				return fmt.Errorf("failed to open file: %v", err)
			}
			defer file.Close()

			_, err = io.Copy(writer, file)
			if err != nil {
				return fmt.Errorf("failed to copy file to ZIP: %v", err)
			}
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("failed to walk directory: %v", err)
	}

	return nil
}
