package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
)

// GitObject represents a Git object (commit, tree, blob, tag)
type GitObject struct {
	Type string
	Size int
	Data []byte
	SHA1 string
}

// ExtractRefsFromPack reads a packfile and returns all SHA1 references found inside its objects
func ExtractRefsFromPack(packPath string) ([]string, error) {
	f, err := os.Open(packPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// Use a memory storage for the scanner
	scanner := packfile.NewScanner(f)

	var refs []string

	// Consume the header: Signature (4), Version (4), Count (4)
	// Some versions of go-git Scanner handle this differently.
	// We'll trust NextObjectHeader handles it or fails.

	for {
		// Read next object header
		h, err := scanner.NextObjectHeader()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		// Read object content
		var buf bytes.Buffer
		_, _, err = scanner.NextObject(&buf)
		if err != nil {
			return nil, err
		}

		// Decode object to find refs
		var typeStr string
		switch h.Type {
		case plumbing.CommitObject:
			typeStr = "commit"
		case plumbing.TreeObject:
			typeStr = "tree"
		case plumbing.TagObject:
			typeStr = "tag"
		default:
			// Data already consumed to buf, just continue
			continue
		}

		data := buf.Bytes()

		gitObj := GitObject{
			Type: typeStr,
			Data: data,
		}

		objRefs := GetReferencedSHA1(gitObj)
		refs = append(refs, objRefs...)
	}

	return refs, nil
}

// WorkerArgs holds common arguments for workers
type WorkerArgs struct {
	BaseURL           string
	OutputDir         string
	Retry             int
	Timeout           time.Duration
	Headers           map[string]string
	ForceDownload     bool
	MaxFilesPerDomain int
}

// processTasksWithWaitGroup uses a WaitGroup to track individual tasks
func processTasksWithWaitGroup(initialTasks []string, worker Worker, jobs int, args WorkerArgs) {
	worker.Init(args.BaseURL, args.OutputDir, args.Retry, args.Timeout, args.Headers, args.ForceDownload)

	fmt.Printf("[*] Starting %d parallel workers for processing %d tasks\n", jobs, len(initialTasks))

	tasksChan := make(chan string, 100000)
	var wg sync.WaitGroup     // Waits for workers to exit
	var taskWg sync.WaitGroup // Waits for all tasks to be completed

	seen := make(map[string]bool)
	var seenLock sync.Mutex

	// Track file count and implement limit
	fileCount := 0
	limitReached := false
	maxFiles := args.MaxFilesPerDomain
	if maxFiles <= 0 {
		maxFiles = 15000 // Default if not set
	}

	// Start workers
	for i := 0; i < jobs; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for task := range tasksChan {
				newTasks, err := worker.DoTask(task, args.BaseURL, args.OutputDir, args.Retry, args.Timeout, args.Headers)
				if err != nil {
					// Be quiet about failures as some objects might not be fetchable or exist
				}

				if len(newTasks) > 0 {
					seenLock.Lock()
					for _, nt := range newTasks {
						if !seen[nt] {
							if fileCount < maxFiles {
								seen[nt] = true
								fileCount++
								taskWg.Add(1)
								tasksChan <- nt
							} else if !limitReached {
								limitReached = true
								fmt.Printf("[-] Maximum file limit (%d) reached for domain %s\n", maxFiles, args.BaseURL)
							}
						}
					}
					seenLock.Unlock()
				}
				taskWg.Done()
			}
		}(i)
	}

	// Add initial tasks
	seenLock.Lock()
	for _, task := range initialTasks {
		if !seen[task] {
			if fileCount < maxFiles {
				seen[task] = true
				fileCount++
				taskWg.Add(1)
				tasksChan <- task
			} else if !limitReached {
				limitReached = true
				fmt.Printf("[-] Maximum file limit (%d) reached for domain %s\n", maxFiles, args.BaseURL)
			}
		}
	}
	seenLock.Unlock()

	// Wait for all tasks to finish
	taskWg.Wait()
	close(tasksChan)
	wg.Wait()
}

// ParseGitIndex parses the .git/index file and returns a list of object SHA1s
func ParseGitIndex(indexPath string) ([]string, error) {
	f, err := os.Open(indexPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	idx := &index.Index{}
	decoder := index.NewDecoder(f)
	if err := decoder.Decode(idx); err != nil {
		return nil, err
	}

	var objs []string
	for _, entry := range idx.Entries {
		objs = append(objs, entry.Hash.String())
	}

	return objs, nil
}

// GetReferencedSHA1 returns all the SHA1 references in the given Git object
func GetReferencedSHA1(obj GitObject) []string {
	refs := []string{}

	switch obj.Type {
	case "commit":
		// Parse commit object to find tree and parent commits
		lines := strings.Split(string(obj.Data), "\n")
		for _, line := range lines {
			if strings.HasPrefix(line, "tree ") {
				treeHash := strings.TrimSpace(strings.TrimPrefix(line, "tree "))
				if isValidSHA1(treeHash) {
					refs = append(refs, treeHash)
				}
			} else if strings.HasPrefix(line, "parent ") {
				parentHash := strings.TrimSpace(strings.TrimPrefix(line, "parent "))
				if isValidSHA1(parentHash) {
					refs = append(refs, parentHash)
				}
			}
		}
	case "tree":
		// Parse tree object to find child objects
		// Tree objects are binary format, but we can do a simple scan for SHA1s
		// This is a simplified approach - in practice, you'd parse the binary format
		dataStr := string(obj.Data)
		re := regexp.MustCompile(`[0-9a-fA-F]{40}`)
		matches := re.FindAllString(dataStr, -1)
		for _, match := range matches {
			if isValidSHA1(match) && !contains(refs, match) {
				refs = append(refs, match)
			}
		}
	case "blob":
		// Blobs don't typically reference other objects
		break
	case "tag":
		// Tags can reference other objects
		// Similar to commit, we can scan for SHA1s
		re := regexp.MustCompile(`[0-9a-fA-F]{40}`)
		matches := re.FindAllString(string(obj.Data), -1)
		for _, match := range matches {
			if isValidSHA1(match) && !contains(refs, match) {
				refs = append(refs, match)
			}
		}
	default:
		fmt.Printf("error: unexpected object type: %s\n", obj.Type)
	}

	return refs
}

// isValidSHA1 checks if a string is a valid SHA1 hash
func isValidSHA1(hash string) bool {
	if len(hash) != 40 {
		return false
	}

	re := regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	return re.MatchString(hash)
}

// contains checks if a slice contains a string
func contains(slice []string, str string) bool {
	for _, v := range slice {
		if v == str {
			return true
		}
	}
	return false
}

// FindRefs finds Git references in a file
func FindRefs(filePath string) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var refs []string
	scanner := bufio.NewScanner(file)

	// Regular expression to find Git references
	refRegex := regexp.MustCompile(`refs(/[a-zA-Z0-9\-\.\_\*]+)+`)

	for scanner.Scan() {
		line := scanner.Text()
		matches := refRegex.FindAllString(line, -1)

		for _, match := range matches {
			// Remove trailing asterisks (wildcards)
			cleanRef := strings.TrimSuffix(match, "*")

			// Check if it's a safe path
			if isSafePath(cleanRef) {
				// Add both the ref and its log
				refs = append(refs, ".git/"+cleanRef)
				refs = append(refs, ".git/logs/"+cleanRef)
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return refs, nil
}

// FindObjectsFromPackedRefs finds objects from packed-refs file
func FindObjectsFromPackedRefs(filePath string) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var objects []string
	scanner := bufio.NewScanner(file)

	// Regular expression to find SHA1 hashes in packed-refs
	sha1Regex := regexp.MustCompile(`^([0-9a-fA-F]{40})`)

	for scanner.Scan() {
		line := scanner.Text()
		matches := sha1Regex.FindStringSubmatch(line)

		if len(matches) > 1 {
			sha1 := matches[1]
			if isValidSHA1(sha1) {
				objects = append(objects, sha1)
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return objects, nil
}

// FindObjectsFromRefs finds objects from refs files
func FindObjectsFromRefs(refsDir string) ([]string, error) {
	var objects []string

	err := filepath.Walk(refsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		// Read the ref file
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}

		// Look for SHA1s in the content
		contentStr := strings.TrimSpace(string(content))
		if isValidSHA1(contentStr) {
			objects = append(objects, contentStr)
		} else {
			// Also look for SHA1s in multi-line content
			lines := strings.Split(contentStr, "\n")
			for _, line := range lines {
				parts := strings.Fields(line)
				for _, part := range parts {
					if isValidSHA1(part) {
						objects = append(objects, part)
					}
				}
			}
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	return objects, nil
}

// FindObjectsFromLogs finds objects from log files
func FindObjectsFromLogs(logsDir string) ([]string, error) {
	var objects []string

	err := filepath.Walk(logsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		// Read the log file
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}

		// Look for SHA1s in the content (they appear in git logs)
		contentStr := string(content)
		sha1Regex := regexp.MustCompile(`[0-9a-fA-F]{40}`)
		matches := sha1Regex.FindAllString(contentStr, -1)

		for _, match := range matches {
			if isValidSHA1(match) && !contains(objects, match) {
				objects = append(objects, match)
			}
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	return objects, nil
}

// FindPacksFromInfoPacks finds pack files from info/packs file
func FindPacksFromInfoPacks(filePath string) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var packs []string
	scanner := bufio.NewScanner(file)

	// Regular expression to find pack file names
	packRegex := regexp.MustCompile(`pack-([a-f0-9A-F]{40})\.pack`)

	for scanner.Scan() {
		line := scanner.Text()
		matches := packRegex.FindAllStringSubmatch(line, -1)

		for _, match := range matches {
			if len(match) > 1 {
				sha1 := match[1]
				if isValidSHA1(sha1) {
					packs = append(packs, sha1)
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return packs, nil
}
