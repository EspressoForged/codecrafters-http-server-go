/*
1) Refactor BuildRequest
-- body
3) Implement Response
-- error handling
-- Refactor to use Response
*/
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const CRLF = "\r\n"

type Config struct {
	Directory string
	WaitGroup sync.WaitGroup
}

type Request struct {
	Method   string
	URI      string
	Protocol string

	Headers map[string]string
}

func BuildRequest(buf string) (Request, error) {
	request := Request{"", "", "", map[string]string{}}

	lines := strings.Split(buf, CRLF)
	if len(lines) == 0 {
		fmt.Println("Empty request")
		return request, errors.New("empty request")
	}
	if len(lines) < 2 {
		fmt.Println("Invalid HTTP/1.1 request")
		return request, errors.New("envalid HTTP/1.1 request")
	}
	requestLine := strings.Split(lines[0], " ")
	request.Method = requestLine[0]
	request.URI = requestLine[1]
	request.Protocol = requestLine[2]

	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			keyValue := strings.Split(lines[i], ": ")
			request.Headers[keyValue[0]] = keyValue[1]
		}
	}

	// Check that the Host header is present
	_, exists := request.Headers["Host"]
	if !exists {
		fmt.Println("Invalid HTTP/1.1 request")
		return Request{"", "", "", map[string]string{}}, errors.New("invalid HTTP/1.1 request")
	}

	return request, nil
}

func handleConnection(config *Config, conn net.Conn) {
	defer config.WaitGroup.Done()
	defer conn.Close()

	// Set a read timeout to prevent hanging connections
	conn.SetReadDeadline(time.Now().Add(30 * time.Second))

	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err != nil {
		fmt.Println("Error reading connection: ", err)
		return
	}

	// Only use the bytes that were actually read
	req := string(buf[:n])
	request, err := BuildRequest(req)
	if err != nil {
		return // Error message displayed by BuildRequest
	}

	var status string
	headers := []string{}
	body := ""

	switch request.Method {
	case "GET":
		{
			if request.URI == "/" {
				status = "HTTP/1.1 200 OK"
			} else if strings.HasPrefix(request.URI, "/echo/") {
				body = strings.TrimPrefix(request.URI, "/echo/")
				bodyLength := len(body)

				headers = append(headers, "Content-Type: text/plain")
				header_val := fmt.Sprintf("Content-Length: %d", bodyLength)
				headers = append(headers, header_val)
				headers = append(headers, "")

				status = "HTTP/1.1 200 OK"
			} else if strings.HasPrefix(request.URI, "/user-agent") {
				body = request.Headers["User-Agent"]
				bodyLength := len(body)

				headers = append(headers, "Content-Type: text/plain")
				header_val := fmt.Sprintf("Content-Length: %d", bodyLength)
				headers = append(headers, header_val)
				headers = append(headers, "")

				status = "HTTP/1.1 200 OK"
			} else if strings.HasPrefix(request.URI, "/files/") {
				if config.Directory == "" {
					fmt.Println("Invalid file storage directory")
					return
				}
				fileName := strings.TrimPrefix(request.URI, "/files/")
				filePath := strings.Join([]string{config.Directory, fileName}, "")

				// Test for file existence
				_, err := os.Stat(filePath)
				if errors.Is(err, os.ErrNotExist) {
					fmt.Printf("File '%s' does not exist.\n", filePath)
					status = "HTTP/1.1 404 Not Found"
				} else {
					// Try to open the filepath and read the data
					content, err := os.ReadFile(filePath)
					if err != nil {
						fmt.Printf("Error reading file '%s': %v\n", filePath, err)
						status = "HTTP/1.1 404 Not Found"
					} else {
						body = string(content)
						bodyLength := len(body)
						headers = append(headers, "Content-Type: application/octet-stream")
						header_val := fmt.Sprintf("Content-Length: %d", bodyLength)
						headers = append(headers, header_val)
						headers = append(headers, "")
						status = "HTTP/1.1 200 OK"
					}
				}
			} else {
				status = "HTTP/1.1 404 Not Found"
			}
		}
	case "POST":
		{
			fmt.Println("POST")
			status = "HTTP/1.1 404 Not Found"
		}
	default:
		{
			fmt.Println("Default")
			status = "HTTP/1.1 404 Not Found"
		}
	}

	// Build the response
	flatHeaders := strings.Join(headers, CRLF)
	msg := []string{status, flatHeaders, body}
	flatMsg := strings.Join(msg, CRLF)

	// Set write timeout
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err = conn.Write([]byte(flatMsg))
	if err != nil {
		fmt.Println("Error writing response:", err)
		return
	}
}

func main() {
	fmt.Println("Logs from your program will appear here!")

	// Populate the config
	config := Config{}
	directoryPtr := flag.String("directory", "", "directory where the files are stored, as an absolute path")
	flag.Parse()
	config.Directory = *directoryPtr

	// Create context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Set up signal handling for graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	l, err := net.Listen("tcp", "0.0.0.0:4221")
	if err != nil {
		fmt.Println("Failed to bind to port 4221")
		os.Exit(1)
	}
	defer l.Close()

	fmt.Println("Server listening on :4221")

	// Goroutine to handle shutdown signal
	go func() {
		<-sigChan
		fmt.Println("\nReceived shutdown signal, gracefully shutting down...")
		cancel()
		l.Close() // Close listener to break out of Accept loop
	}()

	// Main accept loop
acceptLoop:
	for {
		select {
		case <-ctx.Done():
			fmt.Println("Context cancelled, stopping accept loop")
			break acceptLoop
		default:
			// Set a timeout on Accept to allow periodic checking of context
			if tcpListener, ok := l.(*net.TCPListener); ok {
				tcpListener.SetDeadline(time.Now().Add(1 * time.Second))
			}

			conn, err := l.Accept()
			if err != nil {
				// Check if this is a timeout error and context is still active
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					if ctx.Err() == nil {
						continue // Timeout but no shutdown signal, keep trying
					}
				}

				// Check if we're shutting down
				if ctx.Err() != nil {
					fmt.Println("Shutting down, no longer accepting connections")
					break acceptLoop
				}

				fmt.Println("Error accepting connection:", err.Error())
				continue
			}

			// Dispatch connection to goroutine
			config.WaitGroup.Add(1)
			go handleConnection(&config, conn)
		}

		// Break out of loop if context is cancelled
		if ctx.Err() != nil {
			break acceptLoop
		}
	}

	fmt.Println("Waiting for in-flight connections to complete...")

	// Wait for all goroutines to complete with timeout
	done := make(chan struct{})
	go func() {
		config.WaitGroup.Wait()
		close(done)
	}()

	// Wait for either all goroutines to finish or timeout (30 seconds)
	select {
	case <-done:
		fmt.Println("All connections completed gracefully")
	case <-time.After(30 * time.Second):
		fmt.Println("Timeout waiting for connections to complete, forcing shutdown")
	}

	fmt.Println("Server shutdown complete")
}
