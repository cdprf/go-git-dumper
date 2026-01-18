package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Downloader handles concurrent file downloads
type Downloader struct {
	client  *http.Client
	baseURL string
	output  string
	headers map[string]string
	jobs    int
	retry   int
	timeout time.Duration
	wg      sync.WaitGroup
	queue   chan string
	results chan []string
	errors  chan error
}

// NewDownloader creates a new downloader instance
func NewDownloader(baseURL, output string, jobs, retry int, timeout time.Duration, headers map[string]string) *Downloader {
	client := &http.Client{
		Timeout: timeout,
	}

	return &Downloader{
		client:  client,
		baseURL: baseURL,
		output:  output,
		headers: headers,
		jobs:    jobs,
		retry:   retry,
		timeout: timeout,
		queue:   make(chan string, 100),
		results: make(chan []string, 100),
		errors:  make(chan error, 100),
	}
}

// Start begins the download process
func (d *Downloader) Start(initialTasks []string) error {
	// Start workers
	for i := 0; i < d.jobs; i++ {
		d.wg.Add(1)
		go d.worker(i)
	}

	// Add initial tasks to queue
	go func() {
		for _, task := range initialTasks {
			d.queue <- task
		}
	}()

	// Close queue when all workers are done
	go func() {
		d.wg.Wait()
		close(d.queue)
		close(d.results)
		close(d.errors)
	}()

	// Process results
	taskSet := make(map[string]bool)
	for task := range initialTasks {
		taskSet[initialTasks[task]] = true
	}

	for {
		select {
		case newTasks, ok := <-d.results:
			if !ok {
				return nil // Channel closed, all done
			}
			for _, task := range newTasks {
				if !taskSet[task] {
					taskSet[task] = true
					d.queue <- task
				}
			}
		case err, ok := <-d.errors:
			if ok {
				return err
			}
		}
	}
}

// worker performs the actual downloading
func (d *Downloader) worker(workerID int) {
	defer d.wg.Done()

	for task := range d.queue {
		// Skip if file already exists
		outputPath := filepath.Join(d.output, task)
		if _, err := os.Stat(outputPath); err == nil {
			fmt.Printf("[-] Already downloaded %s/%s\n", d.baseURL, task)
			continue
		}

		// Attempt download with retries
		var resp *http.Response
		var err error
		for attempt := 0; attempt < d.retry; attempt++ {
			resp, err = d.downloadFile(task)
			if err == nil {
				break
			}
			time.Sleep(time.Second * time.Duration(attempt+1)) // Exponential backoff
		}

		if err != nil {
			fmt.Printf("[-] Failed to download %s/%s after %d attempts: %v\n", d.baseURL, task, d.retry, err)
			continue
		}

		if resp == nil {
			continue
		}

		defer resp.Body.Close()

		// Verify response
		valid, errorMsg := verifyResponse(resp)
		if !valid {
			fmt.Fprintf(os.Stderr, errorMsg, d.baseURL, task)
			continue
		}

		// Create output directory if needed
		err = createIntermediateDirs(outputPath)
		if err != nil {
			fmt.Printf("[-] Failed to create directories for %s: %v\n", outputPath, err)
			continue
		}

		// Write file
		outFile, err := os.Create(outputPath)
		if err != nil {
			fmt.Printf("[-] Failed to create file %s: %v\n", outputPath, err)
			continue
		}

		_, err = io.Copy(outFile, resp.Body)
		outFile.Close()
		if err != nil {
			fmt.Printf("[-] Failed to write file %s: %v\n", outputPath, err)
			continue
		}

		fmt.Printf("[-] Successfully downloaded %s/%s [%d]\n", d.baseURL, task, resp.StatusCode)

		// Process response for additional tasks (for recursive downloads)
		if strings.HasSuffix(task, "/") {
			// This is a directory, parse for additional files
			newTasks := d.parseDirectoryListing(resp, task)
			if len(newTasks) > 0 {
				d.results <- newTasks
			}
		}
	}
}

// downloadFile performs a single file download
func (d *Downloader) downloadFile(filePath string) (*http.Response, error) {
	fullURL := fmt.Sprintf("%s/%s", strings.TrimRight(d.baseURL, "/"), strings.TrimLeft(filePath, "/"))

	req, err := http.NewRequest("GET", fullURL, nil)
	if err != nil {
		return nil, err
	}

	// Add headers
	for k, v := range d.headers {
		req.Header.Set(k, v)
	}

	return d.client.Do(req)
}

// parseDirectoryListing extracts file paths from a directory listing HTML page
func (d *Downloader) parseDirectoryListing(resp *http.Response, basePath string) []string {
	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "text/html") {
		return nil
	}

	// Read response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	// Simple HTML parsing to find links
	// Note: This is a simplified version - in practice, you'd want to use an HTML parser
	tasks := []string{}

	// Look for href attributes in anchor tags
	contentStr := string(body)
	start := 0
	for {
		hrefStart := strings.Index(contentStr[start:], `href="`)
		if hrefStart == -1 {
			break
		}
		hrefStart += start + 6 // Move past 'href="'

		hrefEnd := strings.Index(contentStr[hrefStart:], `"`)
		if hrefEnd == -1 {
			break
		}
		hrefEnd += hrefStart

		link := contentStr[hrefStart:hrefEnd]

		// Check if it's a safe path and not an external link
		if isSafePath(link) && !strings.HasPrefix(link, "http") {
			fullPath := filepath.Join(basePath, link)
			// Normalize the path to remove any .. components
			fullPath = filepath.Clean(fullPath)
			// Ensure it's still under the base path
			if strings.HasPrefix(fullPath, basePath) || basePath == "./" {
				tasks = append(tasks, fullPath)
			}
		}

		start = hrefEnd + 1
	}

	return tasks
}
