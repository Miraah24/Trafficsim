package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type OverpassResponse struct {
	Elements []Element `json:"elements"`
}

type Element struct {
	ID       int64             `json:"id"`
	Geometry []Geometry        `json:"geometry"`
	Tags     map[string]string `json:"tags"`
}

type Geometry struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type Intersection struct {
	ID  string
	Lat float64
	Lon float64
}

type Road struct {
	ID         string
	From, To   *Intersection
	Distance   float64
	MaxSpeed   float64
	ActiveCars []*Vehicle
	Mu         sync.RWMutex
}

type Vehicle struct {
	ID          string
	CurrentRoad *Road
	Position    float64
	Speed       float64
	Active      bool
}

type World struct {
	Nodes map[string]*Intersection
	Roads []*Road
}

type TrafficEvent struct {
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	Wait float64 `json:"wait_time"`
}

var (
	logMutex   sync.Mutex
	trafficLog []TrafficEvent
)


func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const R = 6371000
	phi1 := lat1 * math.Pi / 180
	phi2 := lat2 * math.Pi / 180
	deltaPhi := (lat2 - lat1) * math.Pi / 180
	deltaLambda := (lon2 - lon1) * math.Pi / 180
	a := math.Sin(deltaPhi/2)*math.Sin(deltaPhi/2) +
		math.Cos(phi1)*math.Cos(phi2)*math.Sin(deltaLambda/2)*math.Sin(deltaLambda/2)
	return R * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

func (w *World) findRoadsStartingAt(nodeID string) []*Road {
	var nextRoads []*Road
	for _, r := range w.Roads {
		if r.From.ID == nodeID {
			nextRoads = append(nextRoads, r)
		}
	}
	return nextRoads
}

func (v *Vehicle) Drive(ticker <-chan time.Time, world *World, done <-chan bool) {
	v.Active = true
	dt := 0.1

	for {
		select {
		case <-ticker:
			if !v.Active {
				return
			}
			leader, gap := v.findLeader()
			accel := v.calculateAcceleration(leader, gap)

			v.Speed += accel * dt
			if v.Speed < 0 {
				v.Speed = 0
			}
			v.Position += v.Speed * dt

			v.recordTraffic()

			if v.Position >= v.CurrentRoad.Distance {
				v.handleIntersection(world)
			}
		case <-done:
			return
		}
	}
}

func (v *Vehicle) findLeader() (*Vehicle, float64) {
	v.CurrentRoad.Mu.RLock()
	defer v.CurrentRoad.Mu.RUnlock()

	var leader *Vehicle
	minGap := math.MaxFloat64
	for _, other := range v.CurrentRoad.ActiveCars {
		if other.ID == v.ID {
			continue
		}
		gap := other.Position - v.Position
		if gap > 0 && gap < minGap {
			minGap = gap
			leader = other
		}
	}
	return leader, minGap
}

func (v *Vehicle) calculateAcceleration(leader *Vehicle, gap float64) float64 {
	a, b, delta, s0, T := 1.5, 2.0, 4.0, 2.0, 1.5
	v0 := v.CurrentRoad.MaxSpeed
	accel := a * (1 - math.Pow(v.Speed/v0, delta))

	if leader != nil {
		dv := v.Speed - leader.Speed
		sStar := s0 + math.Max(0, v.Speed*T+(v.Speed*dv)/(2*math.Sqrt(a*b)))
		accel -= a * math.Pow(sStar/gap, 2)
	}
	return accel
}

func (v *Vehicle) handleIntersection(world *World) {
	v.CurrentRoad.Mu.Lock()
	for i, car := range v.CurrentRoad.ActiveCars {
		if car.ID == v.ID {
			v.CurrentRoad.ActiveCars = append(v.CurrentRoad.ActiveCars[:i], v.CurrentRoad.ActiveCars[i+1:]...)
			break
		}
	}
	v.CurrentRoad.Mu.Unlock()

	nextOptions := world.findRoadsStartingAt(v.CurrentRoad.To.ID)
	if len(nextOptions) > 0 {
		v.CurrentRoad = nextOptions[0]
		v.Position = 0
		v.CurrentRoad.Mu.Lock()
		v.CurrentRoad.ActiveCars = append(v.CurrentRoad.ActiveCars, v)
		v.CurrentRoad.Mu.Unlock()
	} else {
		v.Active = false
	}
}

func (v *Vehicle) recordTraffic() {
	if v.Speed < 2.0 {
		logMutex.Lock()
		trafficLog = append(trafficLog, TrafficEvent{
			Lat:  v.CurrentRoad.To.Lat,
			Lon:  v.CurrentRoad.To.Lon,
			Wait: 0.1,
		})
		logMutex.Unlock()
	}
}

func saveTrafficData() {
	data, _ := json.Marshal(trafficLog)
	os.WriteFile("traffic_results.json", data, 0644)
	fmt.Printf("\nSUCCESS: Logged %d traffic events to traffic_results.json\n", len(trafficLog))
}

func main() {
	fileName := "map_data.json"
	body, err := os.ReadFile(fileName)
	if err != nil {
		fmt.Println("Fetching Map ...")
		query := `[out:json][timeout:90];
(
  way["highway"]["highway"!~"footway|cycleway|path|steps|service"](4.168,73.500,4.182,73.522);
);
out geom;`

		data := url.Values{"data": {query}}
		resp, httpErr := http.Post("https://overpass-api.de/api/interpreter", "application/x-www-form-urlencoded", strings.NewReader(data.Encode()))
		
		if httpErr != nil || resp.StatusCode != 200 {
			fmt.Println("Primary server busy, trying Kumi Systems mirror...")
			resp, _ = http.Post("https://overpass.kumi.systems/api/interpreter", "application/x-www-form-urlencoded", strings.NewReader(data.Encode()))
		}
		defer resp.Body.Close()
		body, _ = io.ReadAll(resp.Body)

		if strings.Contains(string(body), "runtime error") {
			fmt.Println("Overpass is overloaded. Please wait 2 minutes and delete map_data.json before retrying.")
			return
		}
		os.WriteFile(fileName, body, 0644)
	}

	var res OverpassResponse
	if err := json.Unmarshal(body, &res); err != nil {
		fmt.Println("Error parsing JSON. If the file is an HTML error, delete map_data.json and try again.")
		return
	}

	world := &World{Nodes: make(map[string]*Intersection), Roads: []*Road{}}
	getCoordKey := func(g Geometry) string { return fmt.Sprintf("%f,%f", g.Lat, g.Lon) }

	for _, el := range res.Elements {
		for i := 0; i < len(el.Geometry)-1; i++ {
			p1, p2 := el.Geometry[i], el.Geometry[i+1]
			k1, k2 := getCoordKey(p1), getCoordKey(p2)
			if _, ok := world.Nodes[k1]; !ok {
				world.Nodes[k1] = &Intersection{ID: k1, Lat: p1.Lat, Lon: p1.Lon}
			}
			if _, ok := world.Nodes[k2]; !ok {
				world.Nodes[k2] = &Intersection{ID: k2, Lat: p2.Lat, Lon: p2.Lon}
			}

			world.Roads = append(world.Roads, &Road{
				ID:       fmt.Sprintf("%d-%d", el.ID, i),
				From:     world.Nodes[k1],
				To:       world.Nodes[k2],
				Distance: Haversine(p1.Lat, p1.Lon, p2.Lat, p2.Lon),
				MaxSpeed: 11.1,
			})
		}
	}

	if len(world.Roads) == 0 {
		fmt.Println("No roads found. Check if map_data.json contains an error.")
		return
	}

	fmt.Printf("Graph Ready. Spawning 5000 cars on %d roads...\n", len(world.Roads))
	ticker := time.NewTicker(100 * time.Millisecond)
	done := make(chan bool)

	for i := 0; i < 7000; i++ {
		roadIdx := (i * 7) % len(world.Roads)
		v := &Vehicle{ID: fmt.Sprintf("Car-%d", i), CurrentRoad: world.Roads[roadIdx], Speed: 5.0}

		world.Roads[roadIdx].Mu.Lock()
		world.Roads[roadIdx].ActiveCars = append(world.Roads[roadIdx].ActiveCars, v)
		world.Roads[roadIdx].Mu.Unlock()

		go v.Drive(ticker.C, world, done)
	}

	fmt.Println("Simulation in progress... [750s]")
	time.Sleep(750 * time.Second)

	close(done)
	saveTrafficData()
}