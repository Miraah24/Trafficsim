import pandas as pd
import folium
from folium.plugins import HeatMap
import json

with open('traffic_results.json', 'r') as f:
    data = json.load(f)

df = pd.DataFrame(data)

# Initialize the map (Center it on Malé)
# Using coordinates from OSM data
m = folium.Map(location=[4.175, 73.509], zoom_start=15, tiles="Cartodb Positron")

# Create the HeatMap
# group by Lat/Lon to see which intersections have the most "Wait" events
heat_data = [[row['lat'], row['lon'], row['wait_time']] for index, row in df.iterrows()]

HeatMap(heat_data, radius=15, blur=10, min_opacity=0.5).add_to(m)

m.save("traffic_heatmap.html")
print("Heatmap generated: open traffic_heatmap.html in your browser.")