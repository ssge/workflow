//go:build e2e

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"flag"
	"fmt"
	randv2 "math/rand/v2"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	r1 "github.com/ssge/workflow/acceptance/release1"
)

var (
	soakWorkers  = flag.Int("soak-workers", 4, "number of concurrent native acceptance workers")
	soakMinutes  = flag.Float64("soak-minutes", 0, "native acceptance soak duration in minutes; zero disables the test")
	soakSeed     = flag.Int64("soak-seed", 0, "native acceptance soak random seed; zero generates a seed")
	soakURL      = flag.String("soak-url", "", "URL of a separately running native workflow server")
	soakClientID = flag.String("soak-client-id", "", "unique client-machine ID used to isolate process definitions")
)

type soakCase struct {
	workflow string
	instance r1.Instance
	step     int
	tasks    []r1.Task
	marker   string
	amount   int
	seed     string
	payload  string
}

func TestNativeSoak(t *testing.T) {
	if *soakMinutes <= 0 {
		t.Skip("set -soak-minutes to run the native acceptance soak test")
	}
	if *soakWorkers <= 0 {
		t.Fatal("-soak-workers must be positive")
	}

	masterSeed, err := selectedSoakSeed(*soakSeed)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("SOAK master seed=%d workers=%d duration=%s", masterSeed, *soakWorkers, soakDuration(*soakMinutes))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	connection := filepath.Join(t.TempDir(), "workflow.db")
	serverCtx, stopServer := context.WithCancel(context.Background())
	serverDone := make(chan error, 1)
	go func() {
		serverDone <- serve(serverCtx, config{
			driver: "sqlite", connection: connection,
			runners: 2, lease: 30 * time.Second, poll: 25 * time.Millisecond,
		}, listener)
	}()
	t.Cleanup(func() {
		stopServer()
		if err := <-serverDone; err != nil {
			t.Errorf("workflow server: %v", err)
		}
	})

	baseURL := "http://" + listener.Addr().String()
	client := &http.Client{Timeout: 10 * time.Second}
	driver, err := r1.NewNativeDriver(
		baseURL,
		client,
		"soak",
		nil,
		r1.PollConfig{Interval: 100 * time.Millisecond, Timeout: 15 * time.Second},
	)
	if err != nil {
		t.Fatal(err)
	}
	awaitSoakServer(t, baseURL, client)
	runSoakClients(t, driver, masterSeed, *soakWorkers, soakDuration(*soakMinutes),
		func(workerSeed int64, worker int) string {
			return fmt.Sprintf("Soak_%d_%d", uint64(workerSeed), worker)
		})
}

func TestNativeSoakClient(t *testing.T) {
	if *soakURL == "" {
		t.Skip("set -soak-url to run the native acceptance soak client")
	}
	if *soakMinutes <= 0 {
		t.Fatal("-soak-minutes must be positive")
	}
	if *soakWorkers <= 0 {
		t.Fatal("-soak-workers must be positive")
	}
	if *soakClientID == "" {
		t.Fatal("-soak-client-id must uniquely identify this client machine")
	}

	masterSeed, err := selectedSoakSeed(*soakSeed)
	if err != nil {
		t.Fatal(err)
	}
	clientHash := fmt.Sprintf("%x", sha256.Sum256([]byte(*soakClientID)))
	clientTag := "Remote_" + clientHash[:12]
	t.Logf("SOAK CLIENT url=%s client=%q tag=%s master seed=%d workers=%d duration=%s",
		*soakURL, *soakClientID, clientTag, masterSeed, *soakWorkers, soakDuration(*soakMinutes))

	client := &http.Client{Timeout: 10 * time.Second}
	driver, err := r1.NewNativeDriver(
		*soakURL,
		client,
		"soak-client",
		nil,
		r1.PollConfig{Interval: 100 * time.Millisecond, Timeout: 15 * time.Second},
	)
	if err != nil {
		t.Fatal(err)
	}
	awaitSoakServer(t, *soakURL, client)
	runSoakClients(t, driver, masterSeed, *soakWorkers, soakDuration(*soakMinutes),
		func(workerSeed int64, worker int) string {
			return fmt.Sprintf("%s_%d_%d", clientTag, uint64(workerSeed), worker)
		})
}

func runSoakClients(t *testing.T, driver *r1.NativeDriver, masterSeed int64, workerCount int, duration time.Duration, prefix func(int64, int) string) {
	t.Helper()
	runCtx, stopRun := context.WithTimeout(context.Background(), duration)
	defer stopRun()
	workerCtx, cancelWorkers := context.WithCancel(runCtx)
	defer cancelWorkers()

	seedSource := randv2.NewPCG(uint64(masterSeed), uint64(masterSeed>>1)|1)
	seedRandom := randv2.New(seedSource)
	failures := make(chan error, 1)
	var stopOnce sync.Once
	stopOnError := func(worker int, err error) {
		stopOnce.Do(func() {
			t.Logf("SOAK STOP requested by worker=%d error=%v", worker, err)
			failures <- fmt.Errorf("worker %d: %w", worker, err)
			cancelWorkers()
		})
	}

	var workers sync.WaitGroup
	workers.Add(workerCount)
	for worker := 0; worker < workerCount; worker++ {
		workerSeed := seedRandom.Int64()
		workerPrefix := prefix(workerSeed, worker)
		t.Logf("SOAK worker=%d seed=%d process-prefix=%s", worker, workerSeed, workerPrefix)
		go func() {
			defer workers.Done()
			if err := runSoakWorker(t, workerCtx, driver, worker, workerSeed, workerPrefix); err != nil {
				stopOnError(worker, err)
			}
		}()
	}
	<-workersDone(&workers)

	select {
	case err := <-failures:
		t.Fatal(err)
	default:
	}
}

func selectedSoakSeed(configured int64) (int64, error) {
	if configured != 0 {
		return configured, nil
	}
	var bytes [8]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return 0, fmt.Errorf("generate soak seed: %w", err)
	}
	return int64(binary.BigEndian.Uint64(bytes[:])), nil
}

func soakDuration(minutes float64) time.Duration {
	return time.Duration(minutes * float64(time.Minute))
}

func workersDone(workers *sync.WaitGroup) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(done)
	}()
	return done
}

func awaitSoakServer(t *testing.T, baseURL string, client *http.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	requestURL := baseURL + "/v1/definitions?limit=1"
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, requestErr := client.Do(request)
		if requestErr == nil {
			response.Body.Close()
			if response.StatusCode < http.StatusInternalServerError {
				return
			}
		}
		select {
		case <-ctx.Done():
			if requestErr != nil {
				t.Fatal(requestErr)
			}
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func runSoakWorker(t *testing.T, ctx context.Context, driver *r1.NativeDriver, worker int, seed int64, prefix string) error {
	logger := func(format string, args ...any) {
		t.Helper()
		t.Logf("[worker=%d seed=%d] "+format, append([]any{worker, seed}, args...)...)
	}
	source := randv2.NewPCG(uint64(seed), uint64(seed>>1)|1)
	random := randv2.New(source)
	bundles, err := r1.ScenarioBundles(prefix)
	if err != nil {
		return fmt.Errorf("load acceptance bundles: %w", err)
	}
	processes := map[string]string{}
	for _, bundle := range bundles {
		action := fmt.Sprintf("deploy %s as %s", bundle.Name, bundle.ProcessKey)
		logger("ATTEMPT %s", action)
		definition, err := driver.Deploy(ctx, bundle.Files)
		if err != nil {
			return soakOperationError(ctx, action, err)
		}
		if definition.ProcessKey != bundle.ProcessKey {
			return fmt.Errorf("%s returned process key %q", action, definition.ProcessKey)
		}
		processes[bundle.Name] = definition.ProcessKey
		logger("SUCCESS %s", action)
	}
	processes["P6"] = processes["P6-v2"]

	kinds := []string{"P1-P4", "P5", "P6", "P7", "P8", "P9", "P10"}
	batch := 0
	for ctx.Err() == nil {
		count := 1 + random.IntN(len(kinds)*2)
		batch++
		logger("ATTEMPT batch=%d start-count=%d", batch, count)
		active := make([]soakCase, 0, count)
		for i := 0; i < count && ctx.Err() == nil; i++ {
			kind := kinds[random.IntN(len(kinds))]
			current, err := startSoakCase(logger, ctx, driver, random, kind, processes[kind])
			if err != nil {
				return soakOperationError(ctx, "start "+kind, err)
			}
			active = append(active, current)
		}
		for len(active) > 0 && ctx.Err() == nil {
			index := random.IntN(len(active))
			done, err := advanceSoakCase(logger, ctx, driver, random, &active[index])
			if err != nil {
				return soakOperationError(ctx, "progress "+active[index].workflow+" "+active[index].instance.ID, err)
			}
			if done {
				active[index] = active[len(active)-1]
				active = active[:len(active)-1]
			}
		}
		logger("SUCCESS batch=%d completed", batch)
	}
	return nil
}

func startSoakCase(log func(string, ...any), ctx context.Context, driver *r1.NativeDriver, random *randv2.Rand, workflow, processKey string) (soakCase, error) {
	variables := map[string]any{}
	current := soakCase{workflow: workflow}
	switch workflow {
	case "P1-P4":
		variables["input"] = "soak"
	case "P5":
		variables["joined"] = 0
	case "P7":
		current.amount = 1 + random.IntN(12)
		variables["amount"] = current.amount
	case "P8":
		variables["amount"] = "7"
		variables["retained"] = "original"
	case "P9":
		variables["caseName"] = strconv.FormatInt(random.Int64(), 10)
	case "P10":
		current.seed = fmt.Sprintf("seed-%d", random.Int64())
		variables["seed"] = current.seed
	}
	action := fmt.Sprintf("start %s process=%s", workflow, processKey)
	log("ATTEMPT %s", action)
	instance, err := driver.Start(ctx, processKey, variables)
	if err != nil {
		return current, err
	}
	current.instance = instance
	log("SUCCESS %s instance=%s", action, instance.ID)
	return current, nil
}

func advanceSoakCase(log func(string, ...any), ctx context.Context, driver *r1.NativeDriver, random *randv2.Rand, current *soakCase) (bool, error) {
	actionPrefix := current.workflow + " " + current.instance.ID
	switch current.workflow {
	case "P1-P4":
		if current.step == 0 {
			task, err := oneSoakTask(log, ctx, driver, actionPrefix, current.instance, "Activity_1hidco5")
			if err != nil {
				return false, err
			}
			if err := submitSoakTask(log, ctx, driver, actionPrefix, task, map[string]string{"command": "terminate"}); err != nil {
				return false, err
			}
			current.step++
			return false, nil
		}
		return awaitSoakComplete(log, ctx, driver, current, func(snapshot r1.Snapshot) error {
			return expectSoakVariables(snapshot, "executionCount", 1, "decision", "break")
		})
	case "P5":
		if current.step == 0 {
			action := actionPrefix + " query branch tasks"
			log("ATTEMPT %s", action)
			tasks, err := driver.AwaitOpenTasks(ctx, current.instance, "", 2)
			if err != nil {
				return false, err
			}
			if len(tasks) != 2 {
				return false, fmt.Errorf("query returned %d branch tasks", len(tasks))
			}
			if random.IntN(2) == 1 {
				tasks[0], tasks[1] = tasks[1], tasks[0]
			}
			current.tasks = tasks
			log("SUCCESS %s count=2", action)
		}
		if current.step < 2 {
			task := current.tasks[current.step]
			key := "left"
			value := "L"
			if task.ElementID == "Activity_Right" {
				key, value = "right", "R"
			}
			if err := submitSoakTask(log, ctx, driver, actionPrefix, task, map[string]string{key: value}); err != nil {
				return false, err
			}
			current.step++
			return false, nil
		}
		return awaitSoakComplete(log, ctx, driver, current, func(snapshot r1.Snapshot) error {
			return expectSoakVariables(snapshot, "joined", 1, "left", "L", "right", "R")
		})
	case "P6":
		if current.step == 0 {
			task, err := oneSoakTask(log, ctx, driver, actionPrefix, current.instance, "Activity_Work")
			if err != nil {
				return false, err
			}
			if err := submitSoakTask(log, ctx, driver, actionPrefix, task, map[string]string{"proceed": "continue"}); err != nil {
				return false, err
			}
			current.step++
			return false, nil
		}
		return awaitSoakComplete(log, ctx, driver, current, func(snapshot r1.Snapshot) error {
			return expectSoakVariables(snapshot, "marker", "new")
		})
	case "P7":
		return awaitSoakComplete(log, ctx, driver, current, func(snapshot r1.Snapshot) error {
			route := "low"
			if current.amount+2 >= 10 {
				route = "high"
			}
			return expectSoakVariables(snapshot,
				"base", current.amount,
				"score", current.amount+1,
				"adjusted", current.amount+2,
				"route", route,
				"marker", route,
			)
		})
	case "P8":
		elements := []string{"Activity_Intake", "Activity_Review"}
		fields := []map[string]string{{"request": "new-order"}, {"approval": "yes"}}
		if current.step < len(elements) {
			task, err := oneSoakTask(log, ctx, driver, actionPrefix, current.instance, elements[current.step])
			if err != nil {
				return false, err
			}
			if err := submitSoakTask(log, ctx, driver, actionPrefix, task, fields[current.step]); err != nil {
				return false, err
			}
			current.step++
			return false, nil
		}
		return awaitSoakComplete(log, ctx, driver, current, func(snapshot r1.Snapshot) error {
			return expectSoakVariables(snapshot, "summary", "new-order-yes-7-original")
		})
	case "P9":
		if current.step == 0 {
			task, err := oneSoakTask(log, ctx, driver, actionPrefix, current.instance, "Activity_Approve")
			if err != nil {
				return false, err
			}
			choices := []struct {
				value  string
				marker string
			}{{"approve", "approved"}, {"reject", "rejected"}, {"review", "review"}, {"", "default"}}
			choice := choices[random.IntN(len(choices))]
			fields := map[string]string{}
			if choice.value != "" {
				fields["category"] = choice.value
			}
			current.marker = choice.marker
			if err := submitSoakTask(log, ctx, driver, actionPrefix, task, fields); err != nil {
				return false, err
			}
			current.step++
			return false, nil
		}
		return awaitSoakComplete(log, ctx, driver, current, func(snapshot r1.Snapshot) error {
			return expectSoakVariables(snapshot, "marker", current.marker)
		})
	case "P10":
		if current.step == 0 {
			task, err := oneSoakTask(log, ctx, driver, actionPrefix, current.instance, "Activity_Capture")
			if err != nil {
				return false, err
			}
			current.payload = fmt.Sprintf("payload-%d", random.Int64())
			if err := submitSoakTask(log, ctx, driver, actionPrefix, task, map[string]string{"payload": current.payload}); err != nil {
				return false, err
			}
			current.step++
			return false, nil
		}
		return awaitSoakComplete(log, ctx, driver, current, func(snapshot r1.Snapshot) error {
			return expectSoakVariables(snapshot, "result", current.seed+"-"+current.payload)
		})
	default:
		return false, fmt.Errorf("unknown workflow %q", current.workflow)
	}
}

func oneSoakTask(log func(string, ...any), ctx context.Context, driver *r1.NativeDriver, prefix string, instance r1.Instance, element string) (r1.Task, error) {
	action := prefix + " query task " + element
	log("ATTEMPT %s", action)
	tasks, err := driver.AwaitOpenTasks(ctx, instance, element, 1)
	if err != nil {
		return r1.Task{}, err
	}
	if len(tasks) != 1 {
		return r1.Task{}, fmt.Errorf("query %s returned %d tasks", element, len(tasks))
	}
	log("SUCCESS %s task=%s", action, tasks[0].ID)
	return tasks[0], nil
}

func submitSoakTask(log func(string, ...any), ctx context.Context, driver *r1.NativeDriver, prefix string, task r1.Task, fields map[string]string) error {
	action := fmt.Sprintf("%s submit task=%s element=%s fields=%v", prefix, task.ID, task.ElementID, fields)
	log("ATTEMPT %s", action)
	if err := driver.Submit(ctx, task, fields); err != nil {
		return err
	}
	log("SUCCESS %s", action)
	return nil
}

func awaitSoakComplete(log func(string, ...any), ctx context.Context, driver *r1.NativeDriver, current *soakCase, verify func(r1.Snapshot) error) (bool, error) {
	action := current.workflow + " " + current.instance.ID + " await completion"
	log("ATTEMPT %s", action)
	snapshot, err := driver.AwaitInstance(ctx, current.instance, func(snapshot r1.Snapshot) bool {
		return snapshot.State == "COMPLETED" || snapshot.State == "INCIDENT"
	})
	if err != nil {
		return false, err
	}
	if snapshot.State != "COMPLETED" {
		return false, fmt.Errorf("instance entered state %s with variables %v", snapshot.State, snapshot.Variables)
	}
	if err := verify(snapshot); err != nil {
		return false, err
	}
	log("SUCCESS %s", action)
	return true, nil
}

func expectSoakVariables(snapshot r1.Snapshot, expectations ...any) error {
	for i := 0; i < len(expectations); i += 2 {
		key := expectations[i].(string)
		want := expectations[i+1]
		got := snapshot.Variables[key]
		equal := false
		switch want := want.(type) {
		case int:
			switch got := got.(type) {
			case int:
				equal = got == want
			case float64:
				equal = got == float64(want)
			case fmt.Stringer:
				equal = got.String() == strconv.Itoa(want)
			}
		default:
			equal = got == want
		}
		if !equal {
			return fmt.Errorf("variable %s = %v, want %v; variables=%v", key, got, want, snapshot.Variables)
		}
	}
	return nil
}

func soakOperationError(ctx context.Context, action string, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return fmt.Errorf("%s: %w", action, err)
}
