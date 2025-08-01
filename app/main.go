package main

import (
	"context"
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

type Request struct {
	Method   string
	URI      string
	Protocol string

	Headers map[string]string
}

func BuildRequest(buf string) Request {
	method := ""
	uri := ""
	protocol := ""
	headers := map[string]string{}

	lines := strings.Split(buf, CRLF)
	requestLine := strings.Split(lines[0], " ")
	method = requestLine[0]
	uri = requestLine[1]
	protocol = requestLine[2]

	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			// fmt.Println(len(lines[i]), "lines[", i, "]: ", lines[i])
			keyValue := strings.Split(lines[i], ": ")
			// fmt.Println(len(keyValue), keyValue)
			headers[keyValue[0]] = keyValue[1]
		}
	}

	request := Request{method, uri, protocol, headers}

	return request
}

func handleConnection(conn net.Conn, wg *sync.WaitGroup) {
	defer wg.Done()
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
	lines := strings.Split(req, CRLF)

	BuildRequest(req)
	// fmt.Println((request))

	// Check if we have at least one line and it contains spaces
	if len(lines) == 0 {
		fmt.Println("Empty request")
		return
	}
	// for i := 0; i < len(lines); i++ {
	// 	fmt.Println(len(lines[i]), "lines[", i, "]: ", lines[i])
	// }
	// fmt.Println("lines: ", len(lines), "\t", lines)
	// fmt.Println("lines[0]: ", lines[0])
	// fmt.Println("lines[1]: ", lines[1])
	// fmt.Println("lines[2]: ", lines[2])
	parts := strings.Split(lines[0], " ")
	if len(parts) < 2 {
		fmt.Println("Invalid HTTP request format")
		return
	}

	path := parts[1]

	var status string
	headers := []string{}
	body := ""

	if path == "/" {
		status = "HTTP/1.1 200 OK"
	} else if strings.HasPrefix(path, "/echo/") {
		body = strings.TrimPrefix(path, "/echo/")
		bodyLength := len(body)

		headers = append(headers, "Content-Type: text/plain")
		header_val := fmt.Sprintf("Content-Length: %d", bodyLength)
		headers = append(headers, header_val)
		headers = append(headers, "")

		status = "HTTP/1.1 200 OK"
	} else if strings.HasPrefix(path, "/user-agent") {
		parts := strings.Split(lines[2], " ")
		if len(parts) < 2 {
			fmt.Println("Invalid HTTP request format")
			return
		}

		body = parts[1]
		// fmt.Println("body:", body)
		bodyLength := len(body)

		headers = append(headers, "Content-Type: text/plain")
		header_val := fmt.Sprintf("Content-Length: %d", bodyLength)
		headers = append(headers, header_val)
		headers = append(headers, "")

		status = "HTTP/1.1 200 OK"
	} else {
		status = "HTTP/1.1 404 Not Found"
	}

	// Build the response
	flatHeaders := strings.Join(headers, CRLF)
	msg := []string{status, flatHeaders, body}
	flatMsg := strings.Join(msg, CRLF)
	// fmt.Println(flatMsg)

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

	// Create wait group for go routine monitoring
	var wg sync.WaitGroup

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
			wg.Add(1)
			go handleConnection(conn, &wg)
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
		wg.Wait()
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
